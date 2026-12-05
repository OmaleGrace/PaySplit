package splitter

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// RunScheduledSplits executes splits for users who have active rules matching the given frequency
// and have not had a scheduled run for the current period. This is a simple scheduler that
// can be invoked periodically (e.g. every minute) and is safe to run multiple times.
func (r *Runner) RunScheduledSplits(ctx context.Context, now time.Time) error {
	// Find users with active rules for supported frequencies.
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT user_id, pay_cycle_frequency
		FROM split_rules
		WHERE is_active = TRUE AND pay_cycle_frequency IN ('daily','weekly','monthly')
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	type candidate struct {
		UserID uuid.UUID
		Freq   Frequency
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.UserID, &c.Freq); err != nil {
			return err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, c := range candidates {
		periodKey := periodKey(now, c.Freq)
		if periodKey == "" {
			continue
		}
		idem := "schedule:" + c.UserID.String() + ":" + string(c.Freq) + ":" + periodKey

		// Skip if already executed for this period.
		existing, err := r.repo.GetRunByIdempotencyKey(ctx, idem)
		if err != nil {
			slog.Error("scheduler check failed", "user_id", c.UserID, "error", err)
			continue
		}
		if existing != nil {
			continue
		}

		// Determine amount to split: use available main wallet balance (minus 0) as the split amount.
		// For scheduled runs we split the current available balance.
		var walletID, ledgerAccountID uuid.UUID
		err = r.pool.QueryRow(ctx, `SELECT id, ledger_account_id FROM wallets WHERE user_id=$1 AND type='main' ORDER BY created_at ASC LIMIT 1`, c.UserID).Scan(&walletID, &ledgerAccountID)
		if err != nil {
			continue
		}

		bal, err := r.getAccountBalanceTxRead(ctx, ledgerAccountID)
		if err != nil || bal <= 0 {
			continue
		}

		// Execute split for full available balance.
		_, err = r.execute(ctx, c.UserID, walletID, ledgerAccountID, bal, "NGN", "scheduled", periodKey, idem)
		if err != nil {
			slog.Error("scheduled split failed", "user_id", c.UserID, "freq", c.Freq, "period", periodKey, "error", err)
			continue
		}
		slog.Info("scheduled split executed", "user_id", c.UserID, "freq", c.Freq, "period", periodKey, "amount_kobo", bal)
	}
	return nil
}

func (r *Runner) getAccountBalanceTxRead(ctx context.Context, accountID uuid.UUID) (int64, error) {
	var acctType string
	if err := r.pool.QueryRow(ctx, `SELECT account_type FROM ledger_accounts WHERE id=$1`, accountID).Scan(&acctType); err != nil {
		return 0, err
	}
	var bal int64
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE
			WHEN direction='debit' AND $2 IN ('asset','expense') THEN amount_kobo
			WHEN direction='credit' AND $2 IN ('asset','expense') THEN -amount_kobo
			WHEN direction='credit' AND $2 IN ('liability','equity','revenue') THEN amount_kobo
			WHEN direction='debit' AND $2 IN ('liability','equity','revenue') THEN -amount_kobo
			ELSE 0 END), 0)
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.ledger_transaction_id
		WHERE e.account_id=$1 AND t.status IN ('pending','successful')
	`, accountID, acctType).Scan(&bal)
	return bal, err
}

func periodKey(t time.Time, freq Frequency) string {
	t = t.UTC()
	switch freq {
	case FreqDaily:
		return t.Format("2006-01-02")
	case FreqWeekly:
		y, w := t.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", y, w)
	case FreqMonthly:
		return t.Format("2006-01")
	default:
		return ""
	}
}
