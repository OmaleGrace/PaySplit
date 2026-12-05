package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/ledger"
	"github.com/recoding/paysplit/internal/money"
	"github.com/recoding/paysplit/internal/notify"
)

type SplitExecutor interface {
	ExecuteForDeposit(ctx context.Context, userID uuid.UUID, amountKobo int64, currency, depositReference string) (any, error)
}

type WebhookHandler struct {
	pool     *pgxpool.Pool
	paystack *PaystackClient
	ledger   *ledger.Service
	splitter SplitExecutor
	notifier *notify.Service
	secret   string
}

func NewWebhookHandler(pool *pgxpool.Pool, paystack *PaystackClient, ledgerSvc *ledger.Service, splitter SplitExecutor, notifier *notify.Service, webhookSecret string) *WebhookHandler {
	return &WebhookHandler{pool: pool, paystack: paystack, ledger: ledgerSvc, splitter: splitter, notifier: notifier, secret: webhookSecret}
}

type paystackEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func (h *WebhookHandler) HandlePaystack(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	sig := r.Header.Get("X-Paystack-Signature")
	secret := h.secret
	if secret == "" {
		secret = h.paystack.SecretKey
	}
	if !VerifyWebhookSignature(body, sig, secret) {
		h.storeWebhookEvent(r.Context(), "paystack", "unknown", "invalid_signature", false, body, r.Header, "failed", "invalid signature")
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	var evt paystackEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		h.storeWebhookEvent(r.Context(), "paystack", "unknown", "invalid_json", true, body, r.Header, "failed", "invalid json")
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	eventKey := eventKeyFromPayload(evt)
	h.storeWebhookEvent(r.Context(), "paystack", evt.Event, eventKey, true, body, r.Header, "received", "")

	// Idempotent processing: mark processed only once.
	claimed, err := h.claimWebhookEvent(r.Context(), "paystack", eventKey)
	if err != nil {
		slog.Error("webhook claim failed", "error", err)
		http.Error(w, "processing error", http.StatusInternalServerError)
		return
	}
	if !claimed {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","message":"duplicate"}`))
		return
	}

	ctx := r.Context()
	switch evt.Event {
	case "charge.success":
		if err := h.handleChargeSuccess(ctx, evt.Data); err != nil {
			slog.Error("handle charge.success failed", "error", err)
			_, _ = h.pool.Exec(ctx, `UPDATE webhook_events SET status='failed', error_message=$3, processed_at=NOW() WHERE provider=$1 AND event_key=$2`, "paystack", eventKey, truncate(err.Error(), 500))
			// Return 200 to avoid infinite retries when we've stored and can reconcile; but for transient DB issues better 500.
			// We already claimed; mark failed and return 200.
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
	case "transfer.success", "transfer.failed", "transfer.reversed":
		if err := h.handleTransferEvent(ctx, evt.Event, evt.Data); err != nil {
			slog.Error("handle transfer event failed", "event", evt.Event, "error", err)
			_, _ = h.pool.Exec(ctx, `UPDATE webhook_events SET status='failed', error_message=$3, processed_at=NOW() WHERE provider=$1 AND event_key=$2`, "paystack", eventKey, truncate(err.Error(), 500))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
	default:
		_, _ = h.pool.Exec(ctx, `UPDATE webhook_events SET status='ignored', processed_at=NOW() WHERE provider=$1 AND event_key=$2`, "paystack", eventKey)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		return
	}

	_, _ = h.pool.Exec(ctx, `UPDATE webhook_events SET status='processed', processed_at=NOW() WHERE provider=$1 AND event_key=$2`, "paystack", eventKey)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (h *WebhookHandler) handleChargeSuccess(ctx context.Context, data json.RawMessage) error {
	var payload struct {
		Reference string `json:"reference"`
		Amount    int64  `json:"amount"`
		Currency  string `json:"currency"`
		Status    string `json:"status"`
		Customer  struct {
			Email string `json:"email"`
		} `json:"customer"`
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("decode charge payload: %w", err)
	}
	if payload.Reference == "" {
		return fmt.Errorf("missing reference")
	}
	if strings.ToLower(payload.Status) != "success" {
		return nil
	}

	// Verify with Paystack API (never trust webhook alone).
	verified, err := h.paystack.VerifyTransaction(ctx, payload.Reference)
	if err != nil {
		return fmt.Errorf("verify transaction with paystack: %w", err)
	}
	if strings.ToLower(verified.Status) != "success" {
		return fmt.Errorf("transaction not successful at provider")
	}
	amount := verified.Amount
	currency := strings.ToUpper(strings.TrimSpace(verified.Currency))
	if currency == "" {
		currency = "NGN"
	}
	if currency != "NGN" {
		return fmt.Errorf("unsupported currency: %s", currency)
	}

	userID, err := h.resolveUserID(ctx, verified)
	if err != nil {
		return err
	}

	// Idempotent deposit posting by source reference.
	existing, err := h.ledger.GetTransactionBySource(ctx, "paystack", verified.Reference)
	if err != nil {
		return err
	}
	if existing == nil {
		if err := h.postDeposit(ctx, userID, amount, currency, verified.Reference, payload.Metadata); err != nil {
			return err
		}
	} else {
		// ensure marked successful
		_ = h.ledger.UpdateTransactionStatus(ctx, existing.ID, ledger.TxSuccessful)
	}

	// Trigger split (idempotent by deposit reference).
	if h.splitter != nil {
		_, err := h.splitter.ExecuteForDeposit(ctx, userID, amount, currency, verified.Reference)
		if err != nil {
			slog.Error("split execution after deposit failed", "user_id", userID, "reference", verified.Reference, "error", err)
			// Don't fail webhook; split can be retried manually/scheduler.
		}
	}

	if h.notifier != nil {
		var email string
		_ = h.pool.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&email)
		title := "PaySplit: deposit received"
		body := fmt.Sprintf("We received %s in your PaySplit wallet. Reference: %s", money.FormatNGN(money.Kobo(amount)), verified.Reference)
		h.notifier.Send(ctx, userID, notify.ChannelEmail, "deposit.success", title, body, map[string]any{"reference": verified.Reference, "amount_kobo": amount}, email)
		h.notifier.Send(ctx, userID, notify.ChannelInApp, "deposit.success", title, body, map[string]any{"reference": verified.Reference, "amount_kobo": amount}, "")
	}

	return nil
}

func (h *WebhookHandler) resolveUserID(ctx context.Context, verified *VerifyTransactionResponse) (uuid.UUID, error) {
	// 1) metadata.user_id
	if verified.Metadata != nil {
		if v, ok := verified.Metadata["user_id"]; ok {
			if s, ok := v.(string); ok {
				if id, err := uuid.Parse(s); err == nil {
					return id, nil
				}
			}
		}
	}
	// 2) by email
	email := strings.ToLower(strings.TrimSpace(verified.Customer.Email))
	if email != "" {
		var id uuid.UUID
		err := h.pool.QueryRow(ctx, `SELECT id FROM users WHERE email=$1`, email).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, err
		}
	}
	return uuid.Nil, fmt.Errorf("unable to resolve user for deposit reference %s", verified.Reference)
}

func (h *WebhookHandler) postDeposit(ctx context.Context, userID uuid.UUID, amountKobo int64, currency, reference string, metadata map[string]any) error {
	// Locate user's main wallet and system clearing account.
	var walletID, walletLedgerAccountID uuid.UUID
	err := h.pool.QueryRow(ctx, `SELECT id, ledger_account_id FROM wallets WHERE user_id=$1 AND type='main' ORDER BY created_at ASC LIMIT 1`, userID).Scan(&walletID, &walletLedgerAccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("main wallet not found for user")
	}
	if err != nil {
		return err
	}

	sysClearing, err := h.ensureSystemAccount(ctx, "paystack_clearing", "asset", currency)
	if err != nil {
		return err
	}
	sysRevenue, err := h.ensureSystemAccount(ctx, "paystack_settlement", "asset", currency)
	if err != nil {
		return err
	}
	_ = sysRevenue // reserved for future fee modeling

	idem := "deposit:" + reference
	_, err = h.ledger.PostTransaction(ctx, ledger.CreateTransactionInput{
		Reference:       "dep_" + reference,
		IdempotencyKey:  &idem,
		Kind:            "deposit",
		Description:     "Paystack deposit " + reference,
		Currency:        currency,
		TotalAmountKobo: amountKobo,
		Status:          ledger.TxSuccessful,
		SourceProvider:  "paystack",
		SourceReference: reference,
		Metadata:        map[string]any{"user_id": userID, "wallet_id": walletID, "paystack_reference": reference, "raw_metadata": metadata},
		Entries: []ledger.EntryInput{
			{AccountID: sysClearing.ID, Direction: ledger.Debit, AmountKobo: amountKobo},         // cash/clearing asset increases
			{AccountID: walletLedgerAccountID, Direction: ledger.Credit, AmountKobo: amountKobo}, // user wallet liability increases
		},
	})
	return err
}

func (h *WebhookHandler) handleTransferEvent(ctx context.Context, event string, data json.RawMessage) error {
	var payload struct {
		Reference    string `json:"reference"`
		TransferCode string `json:"transfer_code"`
		Status       string `json:"status"`
		Amount       int64  `json:"amount"`
		Currency     string `json:"currency"`
		Reason       string `json:"reason"`
		Recipient    struct {
			RecipientCode string `json:"recipient_code"`
		} `json:"recipient"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("decode transfer payload: %w", err)
	}
	if payload.Reference == "" {
		return nil
	}
	status := mapTransferStatus(event, payload.Status)
	_, err := h.pool.Exec(ctx, `
		UPDATE transfers SET status=$2, paystack_transfer_code=COALESCE(NULLIF($3,''), paystack_transfer_code), failure_reason=CASE WHEN $2='failed' THEN COALESCE(failure_reason,'transfer failed at provider') ELSE failure_reason END, updated_at=NOW()
		WHERE reference=$1
	`, payload.Reference, status, payload.TransferCode)
	if err != nil {
		return err
	}

	// Update split_run_items status
	_, _ = h.pool.Exec(ctx, `UPDATE split_run_items SET status=$2, updated_at=NOW() WHERE id = (SELECT split_run_item_id FROM transfers WHERE reference=$1)`, payload.Reference, status)

	// Update ledger transaction status for the split item
	var ltxID *uuid.UUID
	_ = h.pool.QueryRow(ctx, `SELECT ledger_transaction_id FROM split_run_items WHERE id = (SELECT split_run_item_id FROM transfers WHERE reference=$1)`, payload.Reference).Scan(&ltxID)
	if ltxID != nil {
		switch status {
		case "success":
			_ = h.ledger.UpdateTransactionStatus(ctx, *ltxID, ledger.TxSuccessful)
		case "failed", "reversed":
			// Reverse funds back to wallet: create reversal ledger tx (idempotent by reference)
			_ = h.reverseFailedTransfer(ctx, payload.Reference)
			_ = h.ledger.UpdateTransactionStatus(ctx, *ltxID, ledger.TxFailed)
		}
	}

	// Notify
	var userID uuid.UUID
	var email string
	err = h.pool.QueryRow(ctx, `SELECT t.user_id, u.email FROM transfers t JOIN users u ON u.id=t.user_id WHERE t.reference=$1`, payload.Reference).Scan(&userID, &email)
	if err == nil && h.notifier != nil {
		title := "PaySplit: transfer " + status
		body := fmt.Sprintf("Transfer %s is %s.", payload.Reference, status)
		notifType := "transfer." + status
		if status == "failed" || status == "reversed" {
			notifType = "transfer.failed"
			title = "PaySplit: transfer failed"
			body = fmt.Sprintf("Transfer %s %s. Any reserved funds were reversed to your wallet.", payload.Reference, status)
		}
		h.notifier.Send(ctx, userID, notify.ChannelEmail, notifType, title, body, map[string]any{"reference": payload.Reference, "status": status, "amount_kobo": payload.Amount}, email)
		h.notifier.Send(ctx, userID, notify.ChannelInApp, notifType, title, body, map[string]any{"reference": payload.Reference, "status": status, "amount_kobo": payload.Amount}, "")
	}
	return nil
}

func (h *WebhookHandler) reverseFailedTransfer(ctx context.Context, transferRef string) error {
	// Find original ledger tx and accounts.
	var userID uuid.UUID
	var amount int64
	var currency string
	var walletLedgerAccountID uuid.UUID
	err := h.pool.QueryRow(ctx, `
		SELECT t.user_id, t.amount_kobo, t.currency, w.ledger_account_id
		FROM transfers t
		JOIN split_runs sr ON sr.id=t.split_run_id
		JOIN wallets w ON w.id=sr.wallet_id
		WHERE t.reference=$1
	`, transferRef).Scan(&userID, &amount, &currency, &walletLedgerAccountID)
	if err != nil {
		return err
	}
	sysClearing, err := h.ensureSystemAccount(ctx, "paystack_clearing", "asset", currency)
	if err != nil {
		return err
	}
	idem := "reversal:" + transferRef
	_, err = h.ledger.PostTransaction(ctx, ledger.CreateTransactionInput{
		Reference:       "rev_" + transferRef,
		IdempotencyKey:  &idem,
		Kind:            "reversal",
		Description:     "Reversal for failed transfer " + transferRef,
		Currency:        currency,
		TotalAmountKobo: amount,
		Status:          ledger.TxSuccessful,
		SourceProvider:  "paystack",
		SourceReference: transferRef,
		Metadata:        map[string]any{"transfer_reference": transferRef, "user_id": userID},
		Entries: []ledger.EntryInput{
			{AccountID: sysClearing.ID, Direction: ledger.Debit, AmountKobo: amount},         // reduce clearing
			{AccountID: walletLedgerAccountID, Direction: ledger.Credit, AmountKobo: amount}, // return funds to user wallet
		},
	})
	if err != nil {
		// ignore duplicate/idempotent conflicts surfaced as errors in some cases
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil
		}
		return err
	}
	return nil
}

func (h *WebhookHandler) ensureSystemAccount(ctx context.Context, name, accountType, currency string) (*ledger.Account, error) {
	return h.ledger.GetOrCreateSystemAccount(ctx, name, ledger.AccountType(accountType), currency)
}

func (h *WebhookHandler) storeWebhookEvent(ctx context.Context, provider, eventType, eventKey string, sigValid bool, payload []byte, headers http.Header, status, errMsg string) {
	hdr := map[string]string{}
	for k, v := range headers {
		if len(v) > 0 {
			lk := strings.ToLower(k)
			if lk == "authorization" || strings.Contains(lk, "signature") {
				hdr[k] = "[redacted]"
			} else {
				hdr[k] = v[0]
			}
		}
	}
	hdrJSON, _ := json.Marshal(hdr)
	_, err := h.pool.Exec(ctx, `
		INSERT INTO webhook_events (provider, event_type, event_key, signature_valid, payload, headers, status, error_message)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,NULLIF($8,''))
		ON CONFLICT (provider, event_key) DO UPDATE SET
			signature_valid=EXCLUDED.signature_valid,
			headers=EXCLUDED.headers,
			error_message=COALESCE(EXCLUDED.error_message, webhook_events.error_message)
	`, provider, eventType, eventKey, sigValid, string(payload), string(hdrJSON), status, errMsg)
	if err != nil {
		slog.Error("store webhook event failed", "error", err)
	}
}

func (h *WebhookHandler) claimWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	ct, err := h.pool.Exec(ctx, `
		UPDATE webhook_events SET status='processing'
		WHERE provider=$1 AND event_key=$2 AND status IN ('received','failed')
	`, provider, eventKey)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

func eventKeyFromPayload(evt paystackEvent) string {
	var d map[string]any
	if err := json.Unmarshal(evt.Data, &d); err == nil {
		if ref, ok := d["reference"].(string); ok && ref != "" {
			return evt.Event + ":" + ref
		}
		if id, ok := d["id"]; ok {
			return fmt.Sprintf("%s:%v", evt.Event, id)
		}
	}
	return evt.Event + ":" + uuid.New().String()
}

func mapTransferStatus(event, status string) string {
	switch event {
	case "transfer.success":
		return "success"
	case "transfer.failed":
		return "failed"
	case "transfer.reversed":
		return "reversed"
	}
	switch strings.ToLower(status) {
	case "success":
		return "success"
	case "failed":
		return "failed"
	case "reversed":
		return "reversed"
	default:
		return "processing"
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
