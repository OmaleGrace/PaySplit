package splitter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/kyc"
	"github.com/recoding/paysplit/internal/ledger"
	"github.com/recoding/paysplit/internal/money"
	"github.com/recoding/paysplit/internal/notify"
	"github.com/recoding/paysplit/internal/payments"
)

type Runner struct {
	pool     *pgxpool.Pool
	repo     *Repository
	engine   *Engine
	ledger   *ledger.Service
	paystack *payments.PaystackClient
	notify   *notify.Service
}

type pendingTransfer struct {
	ItemID        uuid.UUID
	TransferID    uuid.UUID
	BeneficiaryID uuid.UUID
	AmountKobo    int64
	Reference     string
}

func NewRunner(pool *pgxpool.Pool, repo *Repository, engine *Engine, ledgerSvc *ledger.Service, paystack *payments.PaystackClient, notifier *notify.Service) *Runner {
	return &Runner{pool: pool, repo: repo, engine: engine, ledger: ledgerSvc, paystack: paystack, notify: notifier}
}

func (r *Runner) ExecuteManual(ctx context.Context, userID uuid.UUID, amountKobo int64, currency, triggerRef, idempotencyKey string) (*SplitRun, error) {
	if amountKobo <= 0 {
		return nil, fmt.Errorf("amount_kobo must be greater than zero")
	}
	if strings.TrimSpace(currency) == "" {
		currency = "NGN"
	}
	currency = strings.ToUpper(currency)
	if currency != "NGN" {
		return nil, fmt.Errorf("only NGN is supported")
	}
	if strings.TrimSpace(idempotencyKey) == "" {
		return nil, fmt.Errorf("idempotency_key (or Idempotency-Key header) is required for manual runs")
	}
	idempotencyKey = "manual:" + userID.String() + ":" + strings.TrimSpace(idempotencyKey)
	wallet, err := r.getMainWallet(ctx, userID)
	if err != nil {
		return nil, err
	}
	return r.execute(ctx, userID, wallet.ID, wallet.LedgerAccountID, amountKobo, currency, "manual", triggerRef, idempotencyKey)
}

func (r *Runner) ExecuteForDeposit(ctx context.Context, userID uuid.UUID, amountKobo int64, currency, depositReference string) (any, error) {
	if amountKobo <= 0 {
		return nil, fmt.Errorf("amount must be greater than zero")
	}
	if currency == "" {
		currency = "NGN"
	}
	wallet, err := r.getMainWallet(ctx, userID)
	if err != nil {
		return nil, err
	}
	idempotencyKey := "deposit:" + depositReference
	return r.execute(ctx, userID, wallet.ID, wallet.LedgerAccountID, amountKobo, currency, "webhook", depositReference, idempotencyKey)
}

type walletRow struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	LedgerAccountID uuid.UUID
	Currency        string
	Status          string
}

func (r *Runner) getMainWallet(ctx context.Context, userID uuid.UUID) (*walletRow, error) {
	w := &walletRow{}
	err := r.pool.QueryRow(ctx, `SELECT id, user_id, ledger_account_id, currency, status FROM wallets WHERE user_id=$1 AND type='main' ORDER BY created_at ASC LIMIT 1`, userID).
		Scan(&w.ID, &w.UserID, &w.LedgerAccountID, &w.Currency, &w.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("main wallet not found for user")
	}
	if err != nil {
		return nil, err
	}
	if w.Status != "active" {
		return nil, fmt.Errorf("main wallet is %s and cannot be used for split execution", w.Status)
	}
	return w, nil
}

func (r *Runner) execute(ctx context.Context, userID, walletID, walletLedgerAccountID uuid.UUID, amountKobo int64, currency, triggerType, triggerRef, idempotencyKey string) (*SplitRun, error) {
	// Idempotency: if run exists, return it.
	existing, err := r.repo.GetRunByIdempotencyKey(ctx, idempotencyKey)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	// Lock the user's main wallet row to serialize splits for same source wallet.
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedWalletID uuid.UUID
	var walletStatus string
	if err := tx.QueryRow(ctx, `SELECT id,status FROM wallets WHERE id=$1 FOR UPDATE`, walletID).Scan(&lockedWalletID, &walletStatus); err != nil {
		return nil, fmt.Errorf("lock wallet: %w", err)
	}
	if walletStatus != "active" {
		return nil, fmt.Errorf("main wallet is %s and cannot be used for split execution", walletStatus)
	}

	// Re-check idempotency after lock.
	var existingID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM split_runs WHERE idempotency_key=$1`, idempotencyKey).Scan(&existingID)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		run, _ := r.repo.GetRunByIdempotencyKey(ctx, idempotencyKey)
		return run, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	rules, err := r.listActiveRulesTx(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	// Apply KYC tier policy to beneficiary disbursements only. Restricted
	// beneficiary rules are persisted as skipped items; savings allocations
	// continue normally.
	verified, tier, err := r.userKYCStatusTx(ctx, tx, userID)
	if err != nil {
		return nil, fmt.Errorf("check kyc status: %w", err)
	}
	dailyLimit, singleLimit := kyc.LimitsForTier(tier)
	var usedToday int64
	if verified && tier > 0 {
		err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(amount_kobo),0) FROM transfers
			WHERE user_id=$1 AND created_at >= NOW() - INTERVAL '24 hours'
			  AND status IN ('pending','processing','success')`, userID).Scan(&usedToday)
		if err != nil {
			return nil, fmt.Errorf("load daily transfer usage: %w", err)
		}
	}
	dailyRemaining := dailyLimit - usedToday
	if dailyRemaining < 0 {
		dailyRemaining = 0
	}
	filteredRules := make([]SplitRule, 0, len(rules))
	var policySkipped []SkippedAllocation
	for _, rule := range rules {
		if rule.DestinationType != DestBeneficiary {
			filteredRules = append(filteredRules, rule)
			continue
		}
		reason := ""
		requested := requestedRuleAmountKobo(amountKobo, rule)
		switch {
		case !verified || tier <= 0:
			reason = "KYC verification required before beneficiary disbursements"
		case requested <= 0:
			reason = "beneficiary rule has an invalid amount"
		case requested > singleLimit:
			reason = fmt.Sprintf("requested amount exceeds KYC single-transfer limit of %d kobo", singleLimit)
		case requested > dailyRemaining:
			reason = fmt.Sprintf("requested amount exceeds remaining KYC daily limit of %d kobo", dailyRemaining)
		}
		if reason != "" {
			policySkipped = append(policySkipped, SkippedAllocation{RuleID: rule.ID, RuleName: rule.Name, RequestedAmountKobo: requested, Reason: reason})
			continue
		}
		dailyRemaining -= requested
		filteredRules = append(filteredRules, rule)
	}
	rules = filteredRules
	// Percentages use the original confirmed salary amount; available funds only
	// determine whether each priority-ordered rule can be fully funded.
	available, err := r.getAccountBalanceTx(ctx, tx, walletLedgerAccountID)
	if err != nil {
		return nil, err
	}
	if triggerType == "manual" && available < amountKobo {
		return nil, fmt.Errorf("manual split amount exceeds available main wallet balance")
	}
	preview, err := r.engine.ComputeWithAvailable(amountKobo, available, rules)
	if err != nil {
		return nil, err
	}
	preview.SkippedAllocations = append(preview.SkippedAllocations, policySkipped...)
	for _, skipped := range policySkipped {
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("rule '%s' skipped: %s", skipped.RuleName, skipped.Reason))
	}

	run := &SplitRun{
		UserID: userID, WalletID: walletID, TriggerType: triggerType, TriggerReference: triggerRef,
		Status: "processing", TotalAmountKobo: amountKobo, AllocatedAmountKobo: preview.AllocatedAmountKobo,
		RemainderAmountKobo: preview.RemainderAmountKobo, Currency: currency,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO split_runs (user_id, wallet_id, trigger_type, trigger_reference, idempotency_key, status, total_amount_kobo, allocated_amount_kobo, remainder_amount_kobo, currency, started_at)
		VALUES ($1,$2,$3,NULLIF($4,''),$5,'processing',$6,$7,$8,$9,NOW())
		RETURNING id, created_at
	`, run.UserID, run.WalletID, run.TriggerType, run.TriggerReference, idempotencyKey, run.TotalAmountKobo, run.AllocatedAmountKobo, run.RemainderAmountKobo, run.Currency).
		Scan(&run.ID, &run.CreatedAt)
	if err != nil {
		return nil, err
	}

	// Prepare system accounts.
	sysClearingID, err := r.getOrCreateSystemAccountTx(ctx, tx, "paystack_clearing", "asset", currency)
	if err != nil {
		return nil, err
	}

	var pending []pendingTransfer
	runStatus := "completed"
	var runErrMsg string

	// Persist every skipped rule so the run history explains what was requested
	// and why no money was allocated.
	for _, skipped := range preview.SkippedAllocations {
		if _, err := tx.Exec(ctx, `INSERT INTO split_run_items (split_run_id,rule_id,destination_type,amount_kobo,status,error_message) VALUES ($1,$2,'internal',$3,'abandoned',$4)`, run.ID, skipped.RuleID, skipped.RequestedAmountKobo, skipped.Reason); err != nil {
			return nil, err
		}
	}

	for _, alloc := range preview.Allocations {
		var itemID uuid.UUID
		err := tx.QueryRow(ctx, `
			INSERT INTO split_run_items (split_run_id, rule_id, beneficiary_id, savings_wallet_id, destination_type, amount_kobo, status)
			VALUES ($1,$2,$3,$4,$5,$6,'pending') RETURNING id
		`, run.ID, alloc.RuleID, alloc.BeneficiaryID, alloc.SavingsWalletID, alloc.DestinationType, alloc.AmountKobo).Scan(&itemID)
		if err != nil {
			return nil, err
		}

		switch alloc.DestinationType {
		case DestSavingsWallet:
			if alloc.SavingsWalletID == nil {
				return nil, fmt.Errorf("savings allocation missing wallet id")
			}
			var savLedgerID uuid.UUID
			var savUserID uuid.UUID
			var savStatus string
			err = tx.QueryRow(ctx, `SELECT user_id, ledger_account_id, status FROM wallets WHERE id=$1`, *alloc.SavingsWalletID).Scan(&savUserID, &savLedgerID, &savStatus)
			if err != nil {
				return nil, fmt.Errorf("lookup savings wallet: %w", err)
			}
			if savUserID != userID {
				return nil, fmt.Errorf("savings wallet does not belong to user")
			}
			if savStatus != "active" {
				return nil, fmt.Errorf("savings wallet is %s", savStatus)
			}

			// Post balanced ledger move: debit user main wallet (liability down) / credit savings wallet (liability up)
			// For liability accounts: debit decreases, credit increases. Moving funds from main to savings:
			// debit main (decrease) credit savings (increase) is not right for "allocation" if both are user liabilities representing funds owed to user.
			// Better model: both wallets are asset-like user funds buckets. We used liability accounts; to move between them:
			// debit savings? No. Simpler: use internal transfer via equity? Easier to treat wallet accounts as asset accounts.
			// But we created as liability. To keep consistent: transfer from main (debit) to savings (credit) means decrease main liability and increase savings liability - that means money moved from main to savings bucket. Yes.
			ltxRef := "split_" + run.ID.String() + "_" + itemID.String()
			_, err = r.postLedgerTx(ctx, tx, ledger.CreateTransactionInput{
				Reference: ltxRef, Kind: "savings_allocation", Description: "Savings allocation from split rule " + alloc.RuleName,
				Currency: currency, TotalAmountKobo: alloc.AmountKobo, Status: ledger.TxSuccessful,
				SourceProvider: "system", SourceReference: run.ID.String(),
				Metadata: map[string]any{"split_run_id": run.ID, "rule_id": alloc.RuleID, "destination_wallet_id": alloc.SavingsWalletID},
				Entries: []ledger.EntryInput{
					{AccountID: walletLedgerAccountID, Direction: ledger.Debit, AmountKobo: alloc.AmountKobo},
					{AccountID: savLedgerID, Direction: ledger.Credit, AmountKobo: alloc.AmountKobo},
				},
			})
			if err != nil {
				return nil, fmt.Errorf("post savings ledger: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE split_run_items SET status='success', updated_at=NOW() WHERE id=$1`, itemID); err != nil {
				return nil, err
			}

		case DestBeneficiary:
			if alloc.BeneficiaryID == nil {
				return nil, fmt.Errorf("beneficiary allocation missing beneficiary id")
			}
			// Ensure beneficiary belongs to user and get details
			var benUserID uuid.UUID
			var recipientCode, accountName, accountNumber, bankCode string
			err = tx.QueryRow(ctx, `SELECT user_id, COALESCE(paystack_recipient_code,''), account_name, account_number, bank_code FROM beneficiaries WHERE id=$1`, *alloc.BeneficiaryID).
				Scan(&benUserID, &recipientCode, &accountName, &accountNumber, &bankCode)
			if err != nil {
				return nil, fmt.Errorf("lookup beneficiary: %w", err)
			}
			if benUserID != userID {
				return nil, fmt.Errorf("beneficiary does not belong to user")
			}

			transferRef := "tr_" + run.ID.String()[:8] + "_" + itemID.String()[:8]
			transferID := uuid.New()
			_, err = tx.Exec(ctx, `
				INSERT INTO transfers (id, user_id, split_run_id, split_run_item_id, beneficiary_id, amount_kobo, currency, reason, status, reference, idempotency_key, paystack_recipient_code)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'pending',$9,$10,NULLIF($11,''))
			`, transferID, userID, run.ID, itemID, *alloc.BeneficiaryID, alloc.AmountKobo, currency, "PaySplit allocation: "+alloc.RuleName, transferRef, "split_item:"+itemID.String(), recipientCode)
			if err != nil {
				return nil, fmt.Errorf("create transfer record: %w", err)
			}

			// Move funds to clearing (pending outbound). debit wallet (decrease user bucket), credit clearing (increase payable/clearing).
			ltxRef := "split_" + run.ID.String() + "_" + itemID.String()
			ltxID, err := r.postLedgerTx(ctx, tx, ledger.CreateTransactionInput{
				Reference: ltxRef, Kind: "split_transfer", Description: "Split transfer to beneficiary " + accountName,
				Currency: currency, TotalAmountKobo: alloc.AmountKobo, Status: ledger.TxPending,
				SourceProvider: "system", SourceReference: run.ID.String(),
				Metadata: map[string]any{"split_run_id": run.ID, "rule_id": alloc.RuleID, "beneficiary_id": alloc.BeneficiaryID, "transfer_reference": transferRef},
				Entries: []ledger.EntryInput{
					{AccountID: walletLedgerAccountID, Direction: ledger.Debit, AmountKobo: alloc.AmountKobo},
					{AccountID: sysClearingID, Direction: ledger.Credit, AmountKobo: alloc.AmountKobo},
				},
			})
			if err != nil {
				return nil, fmt.Errorf("post transfer ledger: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE split_run_items SET ledger_transaction_id=$2, status='processing', updated_at=NOW() WHERE id=$1`, itemID, ltxID); err != nil {
				return nil, err
			}

			pending = append(pending, pendingTransfer{ItemID: itemID, TransferID: transferID, BeneficiaryID: *alloc.BeneficiaryID, AmountKobo: alloc.AmountKobo, Reference: transferRef})

		case DestInternal:
			// Internal reserve: record as successful no-op allocation (funds remain in wallet) but track item.
			if _, err := tx.Exec(ctx, `UPDATE split_run_items SET status='success', updated_at=NOW() WHERE id=$1`, itemID); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported destination type: %s", alloc.DestinationType)
		}
	}

	// Mark run tentative status; transfers may still be pending.
	if len(pending) > 0 {
		runStatus = "processing"
	}
	if _, err := tx.Exec(ctx, `UPDATE split_runs SET status=$2::split_run_status, error_message=NULLIF($3,''), completed_at=CASE WHEN $2::split_run_status IN ('completed','partial','failed') THEN NOW() ELSE NULL END, updated_at=NOW() WHERE id=$1`, run.ID, runStatus, runErrMsg); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	// Execute pending Paystack transfers outside DB tx (network calls).
	for _, p := range pending {
		if err := r.executeTransfer(ctx, userID, p); err != nil {
			slog.Error("transfer execution failed; outcome requires reconciliation", "transfer_id", p.TransferID, "reference", p.Reference, "error", err)
			if isDefinitiveTransferRejection(err) {
				// Only a provider HTTP rejection known to mean the transfer was not
				// accepted is safe to reverse immediately. Timeouts, 5xx, 408, 409,
				// 429, and local/network errors remain processing.
				_, _ = r.pool.Exec(ctx, `UPDATE transfers SET status='failed', failure_reason=$2, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, p.TransferID, truncate(err.Error(), 500))
				_, _ = r.pool.Exec(ctx, `UPDATE split_run_items SET status='failed', error_message=$2, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, p.ItemID, truncate(err.Error(), 500))
				if revErr := r.reverseFailedTransferByReference(ctx, p.Reference); revErr != nil {
					slog.Error("definitively rejected transfer reversal failed", "reference", p.Reference, "error", revErr)
				} else {
					_, _ = r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='reversed', updated_at=NOW() WHERE id = (SELECT ledger_transaction_id FROM split_run_items WHERE id=$1) AND status='pending'`, p.ItemID)
					r.notifyTransferFailure(ctx, userID, p.Reference, p.AmountKobo, err.Error())
				}
			} else {
				// Preserve the reservation. The reconciliation worker queries
				// Paystack by the original reference; it must not initiate a new transfer.
				_, _ = r.pool.Exec(ctx, `UPDATE transfers SET status='processing', failure_reason=$2, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, p.TransferID, truncate(err.Error(), 500))
				_, _ = r.pool.Exec(ctx, `UPDATE split_run_items SET status='processing', error_message=$2, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, p.ItemID, truncate(err.Error(), 500))
			}
		}
	}

	// Finalize run status
	finalStatus := "completed"
	var failedCount, successCount, processingCount int
	_ = r.pool.QueryRow(ctx, `SELECT 
		COUNT(*) FILTER (WHERE status='failed'),
		COUNT(*) FILTER (WHERE status='success'),
		COUNT(*) FILTER (WHERE status IN ('pending','processing'))
		FROM split_run_items WHERE split_run_id=$1`, run.ID).Scan(&failedCount, &successCount, &processingCount)
	if failedCount > 0 && successCount > 0 {
		finalStatus = "partial"
	}
	if failedCount > 0 && successCount == 0 && processingCount == 0 {
		finalStatus = "failed"
	}
	if processingCount > 0 && failedCount == 0 {
		finalStatus = "processing"
	}
	if processingCount > 0 && failedCount > 0 {
		finalStatus = "partial"
	}
	_, _ = r.pool.Exec(ctx, `UPDATE split_runs SET status=$2::split_run_status, completed_at=CASE WHEN $2::split_run_status IN ('completed','partial','failed') THEN NOW() ELSE completed_at END, updated_at=NOW() WHERE id=$1`, run.ID, finalStatus)
	run.Status = finalStatus
	_, _ = r.pool.Exec(ctx, runTotalsSQL, run.ID)

	// Notify (best-effort)
	r.notifySplitResult(ctx, userID, run)

	// Refresh run
	out, err := r.repo.GetRunByIdempotencyKey(ctx, idempotencyKey)
	if err != nil {
		return run, nil
	}
	if out != nil {
		return out, nil
	}
	return run, nil
}

func (r *Runner) executeTransfer(ctx context.Context, userID uuid.UUID, p pendingTransfer) error {
	if r.paystack == nil || r.paystack.SecretKey == "" {
		return fmt.Errorf("paystack is not configured for transfers")
	}
	// Load transfer + beneficiary
	var recipientCode, accountName, accountNumber, bankCode string
	var amount int64
	var currency, reason string
	err := r.pool.QueryRow(ctx, `
		SELECT t.amount_kobo, t.currency, COALESCE(t.reason,''), COALESCE(b.paystack_recipient_code,''), b.account_name, b.account_number, b.bank_code
		FROM transfers t JOIN beneficiaries b ON b.id=t.beneficiary_id
		WHERE t.id=$1
	`, p.TransferID).Scan(&amount, &currency, &reason, &recipientCode, &accountName, &accountNumber, &bankCode)
	if err != nil {
		return err
	}

	if recipientCode == "" {
		recip, err := r.paystack.CreateTransferRecipient(ctx, payments.CreateTransferRecipientRequest{
			Type: "nuban", Name: accountName, AccountNumber: accountNumber, BankCode: bankCode, Currency: "NGN",
		})
		if err != nil {
			return fmt.Errorf("create transfer recipient: %w", err)
		}
		recipientCode = recip.RecipientCode
		_, _ = r.pool.Exec(ctx, `UPDATE beneficiaries SET paystack_recipient_code=$2 WHERE id=$1`, p.BeneficiaryID, recipientCode)
		_, _ = r.pool.Exec(ctx, `UPDATE transfers SET paystack_recipient_code=$2 WHERE id=$1`, p.TransferID, recipientCode)
	}

	resp, err := r.paystack.InitiateTransfer(ctx, payments.InitiateTransferRequest{
		Source: "balance", Amount: amount, Recipient: recipientCode, Reason: reason, Reference: p.Reference,
	})
	if err != nil {
		return fmt.Errorf("initiate transfer: %w", err)
	}
	status := mapPaystackTransferStatus(resp.Status)
	_, _ = r.pool.Exec(ctx, `UPDATE transfers SET status=$2, paystack_transfer_code=$3, paystack_recipient_code=$4, attempt_count=attempt_count+1, last_attempt_at=NOW(), updated_at=NOW(), provider_response=$5::jsonb WHERE id=$1`,
		p.TransferID, status, resp.TransferCode, recipientCode, mustJSON(resp))
	_, _ = r.pool.Exec(ctx, `UPDATE split_run_items SET status=$2, updated_at=NOW() WHERE id=$1`, p.ItemID, status)

	// If transfer succeeded immediately, mark ledger transaction successful.
	if status == "success" {
		_, _ = r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='successful', updated_at=NOW() WHERE id = (SELECT ledger_transaction_id FROM split_run_items WHERE id=$1)`, p.ItemID)
	} else if status == "failed" || status == "reversed" {
		if err := r.reverseFailedTransferByReference(ctx, p.Reference); err != nil {
			return fmt.Errorf("reverse provider-declined transfer: %w", err)
		}
		_, _ = r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='reversed', updated_at=NOW() WHERE id = (SELECT ledger_transaction_id FROM split_run_items WHERE id=$1) AND status='pending'`, p.ItemID)
	}
	return nil
}

func pItemRunRef(ctx context.Context, pool *pgxpool.Pool, itemID uuid.UUID) string {
	var runID uuid.UUID
	_ = pool.QueryRow(ctx, `SELECT split_run_id FROM split_run_items WHERE id=$1`, itemID).Scan(&runID)
	return runID.String() + "_" + itemID.String()
}

func requestedRuleAmountKobo(total int64, rule SplitRule) int64 {
	switch rule.RuleType {
	case RulePercentage:
		if rule.PercentBPS == nil || *rule.PercentBPS <= 0 {
			return 0
		}
		return int64(money.MulPercent(money.Kobo(total), int64(*rule.PercentBPS)))
	case RuleFixed, RuleSavings:
		if rule.FixedAmountKobo == nil {
			return 0
		}
		return *rule.FixedAmountKobo
	default:
		return 0
	}
}

func isDefinitiveTransferRejection(err error) bool {
	var apiErr *payments.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.StatusCode {
	case 400, 401, 403, 422:
		return true
	default:
		return false
	}
}

func mapPaystackTransferStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "success":
		return "success"
	case "failed":
		return "failed"
	case "reversed":
		return "reversed"
	default:
		return "processing" // pending/otp/received
	}
}

func (r *Runner) ListRunItems(ctx context.Context, runID uuid.UUID) ([]SplitRunItem, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, split_run_id, rule_id, beneficiary_id, savings_wallet_id, destination_type, amount_kobo, status, COALESCE(error_message,''), created_at
		FROM split_run_items WHERE split_run_id=$1 ORDER BY created_at ASC
	`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SplitRunItem
	for rows.Next() {
		var it SplitRunItem
		if err := rows.Scan(&it.ID, &it.SplitRunID, &it.RuleID, &it.BeneficiaryID, &it.SavingsWalletID, &it.DestinationType, &it.AmountKobo, &it.Status, &it.ErrorMessage, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (r *Runner) userKYCStatusTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (bool, int, error) {
	var tier int
	var verified bool
	err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(tier),0), COALESCE(BOOL_OR(status='verified'),FALSE) FROM kyc_records WHERE user_id=$1`, userID).Scan(&tier, &verified)
	if err != nil {
		return false, 0, err
	}
	return verified && tier > 0, tier, nil
}

func (r *Runner) reverseFailedTransferByReference(ctx context.Context, transferRef string) error {
	var amount int64
	var currency string
	var walletLedgerAccountID uuid.UUID
	err := r.pool.QueryRow(ctx, `
		SELECT t.amount_kobo, t.currency, w.ledger_account_id
		FROM transfers t
		JOIN split_runs sr ON sr.id=t.split_run_id
		JOIN wallets w ON w.id=sr.wallet_id
		WHERE t.reference=$1
	`, transferRef).Scan(&amount, &currency, &walletLedgerAccountID)
	if err != nil {
		return err
	}

	// Ensure system clearing account exists.
	var clearingID uuid.UUID
	err = r.pool.QueryRow(ctx, `SELECT id FROM ledger_accounts WHERE user_id IS NULL AND name='paystack_clearing' AND currency=$1`, currency).Scan(&clearingID)
	if err != nil {
		return err
	}

	idem := "reversal:" + transferRef
	_, err = r.ledger.PostTransaction(ctx, ledger.CreateTransactionInput{
		Reference:       "rev_" + transferRef,
		IdempotencyKey:  &idem,
		Kind:            "reversal",
		Description:     "Reversal for failed transfer " + transferRef,
		Currency:        currency,
		TotalAmountKobo: amount,
		Status:          ledger.TxSuccessful,
		SourceProvider:  "system",
		SourceReference: transferRef,
		Metadata:        map[string]any{"transfer_reference": transferRef},
		Entries: []ledger.EntryInput{
			{AccountID: clearingID, Direction: ledger.Debit, AmountKobo: amount},
			{AccountID: walletLedgerAccountID, Direction: ledger.Credit, AmountKobo: amount},
		},
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil
		}
		return err
	}
	return nil
}

func (r *Runner) getOrCreateSystemAccountTx(ctx context.Context, tx pgx.Tx, name, accountType, currency string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM ledger_accounts WHERE user_id IS NULL AND name=$1 AND currency=$2`, name, currency).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO ledger_accounts (user_id, name, account_type, currency, is_system) VALUES (NULL,$1,$2,$3,TRUE) RETURNING id`, name, accountType, currency).Scan(&id)
	return id, err
}

func (r *Runner) postLedgerTx(ctx context.Context, tx pgx.Tx, in ledger.CreateTransactionInput) (uuid.UUID, error) {
	// Minimal inline posting within existing tx (keeps atomic with split run creation).
	if len(in.Entries) == 0 {
		return uuid.Nil, fmt.Errorf("no entries")
	}
	var debit, credit int64
	for _, e := range in.Entries {
		if e.AmountKobo <= 0 {
			return uuid.Nil, fmt.Errorf("invalid entry amount")
		}
		if e.Direction == ledger.Debit {
			debit += e.AmountKobo
		} else if e.Direction == ledger.Credit {
			credit += e.AmountKobo
		} else {
			return uuid.Nil, fmt.Errorf("invalid direction")
		}
	}
	if debit != credit {
		return uuid.Nil, fmt.Errorf("unbalanced ledger entries")
	}
	meta, _ := json.Marshal(in.Metadata)
	if in.Currency == "" {
		in.Currency = "NGN"
	}
	if in.Status == "" {
		in.Status = ledger.TxSuccessful
	}
	if in.Reference == "" {
		in.Reference = "ltx_" + uuid.New().String()
	}
	var txID uuid.UUID
	err := tx.QueryRow(ctx, `
		INSERT INTO ledger_transactions (reference, idempotency_key, kind, description, status, currency, total_amount_kobo, metadata, source_provider, source_reference)
		VALUES ($1,NULLIF($2,''),$3,NULLIF($4,''),$5,$6,$7,$8::jsonb,NULLIF($9,''),NULLIF($10,''))
		RETURNING id
	`, in.Reference, strPtr(in.IdempotencyKey), in.Kind, in.Description, in.Status, in.Currency, in.TotalAmountKobo, nullJSON(meta), in.SourceProvider, in.SourceReference).Scan(&txID)
	if err != nil {
		return uuid.Nil, err
	}
	for _, e := range in.Entries {
		if _, err := tx.Exec(ctx, `INSERT INTO ledger_entries (ledger_transaction_id, account_id, direction, amount_kobo) VALUES ($1,$2,$3,$4)`, txID, e.AccountID, e.Direction, e.AmountKobo); err != nil {
			return uuid.Nil, err
		}
	}
	return txID, nil
}

func (r *Runner) getAccountBalanceTx(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) (int64, error) {
	var acctType string
	if err := tx.QueryRow(ctx, `SELECT account_type FROM ledger_accounts WHERE id=$1`, accountID).Scan(&acctType); err != nil {
		return 0, err
	}
	var bal int64
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE
			WHEN direction='debit' AND $2 IN ('asset','expense') THEN amount_kobo
			WHEN direction='credit' AND $2 IN ('asset','expense') THEN -amount_kobo
			WHEN direction='credit' AND $2 IN ('liability','equity','revenue') THEN amount_kobo
			WHEN direction='debit' AND $2 IN ('liability','equity','revenue') THEN -amount_kobo
			ELSE 0 END), 0)
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.ledger_transaction_id
		WHERE e.account_id=$1 AND t.status IN ('pending','successful','reversed')
	`, accountID, acctType).Scan(&bal)
	return bal, err
}

func (r *Runner) listActiveRulesTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]SplitRule, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, user_id, name, rule_type, destination_type, beneficiary_id, savings_wallet_id, percent_bps, fixed_amount_kobo, priority, is_active, pay_cycle_frequency, minimum_balance_kobo, currency, created_at, updated_at
		FROM split_rules WHERE user_id=$1 AND is_active=TRUE ORDER BY priority ASC, created_at ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SplitRule
	for rows.Next() {
		var rule SplitRule
		if err := rows.Scan(&rule.ID, &rule.UserID, &rule.Name, &rule.RuleType, &rule.DestinationType, &rule.BeneficiaryID, &rule.SavingsWalletID, &rule.PercentBPS, &rule.FixedAmountKobo, &rule.Priority, &rule.IsActive, &rule.PayCycleFrequency, &rule.MinimumBalanceKobo, &rule.Currency, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func (r *Runner) notifySplitResult(ctx context.Context, userID uuid.UUID, run *SplitRun) {
	if r.notify == nil {
		return
	}
	var email string
	_ = r.pool.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&email)
	title := "PaySplit: split execution " + run.Status
	body := fmt.Sprintf("Your split run %s completed with status %s. Allocated %s of %s.", run.ID, run.Status, money.FormatNGN(money.Kobo(run.AllocatedAmountKobo)), money.FormatNGN(money.Kobo(run.TotalAmountKobo)))
	notifType := "split.completed"
	if run.Status == "failed" || run.Status == "partial" {
		notifType = "split.failed"
		title = "PaySplit: split execution needs attention"
		body = fmt.Sprintf("Your split run %s finished with status %s. Allocated %s of %s. Please review failed transfers.", run.ID, run.Status, money.FormatNGN(money.Kobo(run.AllocatedAmountKobo)), money.FormatNGN(money.Kobo(run.TotalAmountKobo)))
	}
	r.notify.Send(ctx, userID, notify.ChannelEmail, notifType, title, body, map[string]any{"split_run_id": run.ID, "status": run.Status}, email)
	r.notify.Send(ctx, userID, notify.ChannelInApp, notifType, title, body, map[string]any{"split_run_id": run.ID, "status": run.Status}, "")
}

func (r *Runner) notifyTransferFailure(ctx context.Context, userID uuid.UUID, reference string, amountKobo int64, reason string) {
	if r.notify == nil {
		return
	}
	var email string
	_ = r.pool.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&email)
	title := "PaySplit: transfer failed"
	body := fmt.Sprintf("Transfer %s for %s failed. Reason: %s. Reserved funds were reversed to your wallet.", reference, money.FormatNGN(money.Kobo(amountKobo)), truncate(reason, 200))
	data := map[string]any{"reference": reference, "amount_kobo": amountKobo, "reason": truncate(reason, 200)}
	r.notify.Send(ctx, userID, notify.ChannelEmail, "transfer.failed", title, body, data, email)
	r.notify.Send(ctx, userID, notify.ChannelInApp, "transfer.failed", title, body, data, "")
}

func strPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func nullJSON(b []byte) any {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return string(b)
}
func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ReconcileTransfer asks the provider for the outcome of an already-submitted
// transfer. It deliberately never initiates a second transfer request.
func (r *Runner) ReconcileTransfer(ctx context.Context, transferID uuid.UUID) error {
	if r.paystack == nil || r.paystack.SecretKey == "" {
		return fmt.Errorf("paystack is not configured")
	}
	var reference, currentStatus string
	var itemID *uuid.UUID
	var runID *uuid.UUID
	err := r.pool.QueryRow(ctx, `SELECT reference,status,split_run_item_id,split_run_id FROM transfers WHERE id=$1`, transferID).Scan(&reference, &currentStatus, &itemID, &runID)
	if err != nil {
		return err
	}
	if currentStatus == "success" || currentStatus == "abandoned" {
		return nil
	}
	if currentStatus == "failed" || currentStatus == "reversed" {
		// A prior attempt may have recorded the provider failure but failed before
		// the compensating ledger reversal completed. Retry only the idempotent
		// reversal, never the external transfer.
		if itemID != nil {
			if err := r.reverseFailedTransferByReference(ctx, reference); err != nil {
				return err
			}
			if _, err := r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='reversed',updated_at=NOW() WHERE id=(SELECT ledger_transaction_id FROM split_run_items WHERE id=$1) AND status='pending'`, *itemID); err != nil {
				return err
			}
		}
		if runID != nil {
			return r.refreshSplitRunStatus(ctx, *runID)
		}
		return nil
	}
	resp, err := r.paystack.VerifyTransfer(ctx, reference)
	if err != nil {
		return err
	}
	newStatus := mapPaystackTransferStatus(resp.Status)
	// Do not regress a terminal state if a delayed response races with a webhook.
	if newStatus == "processing" {
		return nil
	}
	_, err = r.pool.Exec(ctx, `UPDATE transfers SET status=$2, paystack_transfer_code=NULLIF($3,''), provider_response=$4::jsonb, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, transferID, newStatus, resp.TransferCode, mustJSON(resp))
	if err != nil {
		return err
	}
	if itemID != nil {
		_, err = r.pool.Exec(ctx, `UPDATE split_run_items SET status=$2, updated_at=NOW() WHERE id=$1 AND status IN ('pending','processing')`, *itemID, newStatus)
		if err != nil {
			return err
		}
		if newStatus == "success" {
			_, err = r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='successful',updated_at=NOW() WHERE id=(SELECT ledger_transaction_id FROM split_run_items WHERE id=$1) AND status='pending'`, *itemID)
			if err != nil {
				return err
			}
		} else if newStatus == "failed" || newStatus == "reversed" {
			if err := r.reverseFailedTransferByReference(ctx, reference); err != nil {
				return fmt.Errorf("reverse unrecoverable transfer %s: %w", reference, err)
			}
			_, err = r.pool.Exec(ctx, `UPDATE ledger_transactions SET status='reversed',updated_at=NOW() WHERE id=(SELECT ledger_transaction_id FROM split_run_items WHERE id=$1) AND status='pending'`, *itemID)
			if err != nil {
				return err
			}
		}
	}
	if runID != nil {
		return r.refreshSplitRunStatus(ctx, *runID)
	}
	return nil
}

func (r *Runner) refreshSplitRunStatus(ctx context.Context, runID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `UPDATE split_runs sr SET status=CASE
		WHEN EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status IN ('pending','processing')) THEN 'processing'
		WHEN EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status IN ('failed','reversed')) AND EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status='success') THEN 'partial'
		WHEN EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status IN ('failed','reversed')) THEN 'failed'
		WHEN EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status='abandoned') AND NOT EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status='success') THEN 'partial'
		ELSE 'completed' END,
		completed_at=CASE WHEN EXISTS(SELECT 1 FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status IN ('pending','processing')) THEN NULL ELSE NOW() END,
		updated_at=NOW() WHERE sr.id=$1`, runID)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, runTotalsSQL, runID)
	return err
}

// runTotalsSQL recomputes a split run's allocated and remainder amounts from the real item
// outcomes, so failed or reversed transfers are never counted as successful allocations.
// Allocated = items that succeeded. Remainder = salary still in the account, i.e. the total
// minus succeeded items and minus transfers that are still reserved (pending/processing).
const runTotalsSQL = `UPDATE split_runs sr SET
	allocated_amount_kobo = COALESCE((SELECT SUM(i.amount_kobo) FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status='success'),0),
	remainder_amount_kobo = sr.total_amount_kobo - COALESCE((SELECT SUM(i.amount_kobo) FROM split_run_items i WHERE i.split_run_id=sr.id AND i.status IN ('success','pending','processing')),0),
	updated_at = NOW()
WHERE sr.id=$1`
