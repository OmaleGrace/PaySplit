package splitter

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) CreateRule(ctx context.Context, rule *SplitRule) error {
	return r.pool.QueryRow(ctx, `
		INSERT INTO split_rules (user_id, name, rule_type, destination_type, beneficiary_id, savings_wallet_id, percent_bps, fixed_amount_kobo, priority, is_active, pay_cycle_frequency, minimum_balance_kobo, currency)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id, created_at, updated_at
	`, rule.UserID, rule.Name, rule.RuleType, rule.DestinationType, rule.BeneficiaryID, rule.SavingsWalletID, rule.PercentBPS, rule.FixedAmountKobo, rule.Priority, rule.IsActive, rule.PayCycleFrequency, rule.MinimumBalanceKobo, rule.Currency).
		Scan(&rule.ID, &rule.CreatedAt, &rule.UpdatedAt)
}

func (r *Repository) ListRulesByUser(ctx context.Context, userID uuid.UUID) ([]SplitRule, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, name, rule_type, destination_type, beneficiary_id, savings_wallet_id, percent_bps, fixed_amount_kobo, priority, is_active, pay_cycle_frequency, minimum_balance_kobo, currency, created_at, updated_at
		FROM split_rules WHERE user_id=$1 ORDER BY priority ASC, created_at ASC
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

func (r *Repository) ListActiveRulesByUser(ctx context.Context, userID uuid.UUID) ([]SplitRule, error) {
	rows, err := r.pool.Query(ctx, `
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

func (r *Repository) GetRule(ctx context.Context, userID, id uuid.UUID) (*SplitRule, error) {
	rule := &SplitRule{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, name, rule_type, destination_type, beneficiary_id, savings_wallet_id, percent_bps, fixed_amount_kobo, priority, is_active, pay_cycle_frequency, minimum_balance_kobo, currency, created_at, updated_at
		FROM split_rules WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&rule.ID, &rule.UserID, &rule.Name, &rule.RuleType, &rule.DestinationType, &rule.BeneficiaryID, &rule.SavingsWalletID, &rule.PercentBPS, &rule.FixedAmountKobo, &rule.Priority, &rule.IsActive, &rule.PayCycleFrequency, &rule.MinimumBalanceKobo, &rule.Currency, &rule.CreatedAt, &rule.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (r *Repository) UpdateRule(ctx context.Context, userID, id uuid.UUID, req UpdateRuleRequest) (*SplitRule, error) {
	rule, err := r.GetRule(ctx, userID, id)
	if err != nil || rule == nil {
		return rule, err
	}
	if req.Name != nil {
		rule.Name = *req.Name
	}
	if req.Priority != nil {
		rule.Priority = *req.Priority
	}
	if req.IsActive != nil {
		rule.IsActive = *req.IsActive
	}
	if req.PayCycleFrequency != nil {
		rule.PayCycleFrequency = Frequency(*req.PayCycleFrequency)
	}
	if req.MinimumBalanceKobo != nil {
		rule.MinimumBalanceKobo = *req.MinimumBalanceKobo
	}
	if req.Percent != nil {
		bps := int(*req.Percent * 100)
		rule.PercentBPS = &bps
		rule.FixedAmountKobo = nil
	}
	if req.FixedAmountKobo != nil {
		rule.FixedAmountKobo = req.FixedAmountKobo
		rule.PercentBPS = nil
	}
	err = r.pool.QueryRow(ctx, `
		UPDATE split_rules SET name=$3, percent_bps=$4, fixed_amount_kobo=$5, priority=$6, is_active=$7, pay_cycle_frequency=$8, minimum_balance_kobo=$9
		WHERE id=$1 AND user_id=$2 RETURNING updated_at
	`, id, userID, rule.Name, rule.PercentBPS, rule.FixedAmountKobo, rule.Priority, rule.IsActive, rule.PayCycleFrequency, rule.MinimumBalanceKobo).Scan(&rule.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (r *Repository) DeleteRule(ctx context.Context, userID, id uuid.UUID) (bool, error) {
	ct, err := r.pool.Exec(ctx, `DELETE FROM split_rules WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

func (r *Repository) CreateRun(ctx context.Context, run *SplitRun, idempotencyKey string) error {
	return r.pool.QueryRow(ctx, `
		INSERT INTO split_runs (user_id, wallet_id, trigger_type, trigger_reference, idempotency_key, status, total_amount_kobo, allocated_amount_kobo, remainder_amount_kobo, currency, started_at)
		VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,$7,$8,$9,$10,NOW())
		ON CONFLICT (idempotency_key) DO UPDATE SET trigger_reference=EXCLUDED.trigger_reference
		RETURNING id, created_at, updated_at
	`, run.UserID, run.WalletID, run.TriggerType, run.TriggerReference, idempotencyKey, run.Status, run.TotalAmountKobo, run.AllocatedAmountKobo, run.RemainderAmountKobo, run.Currency).
		Scan(&run.ID, &run.CreatedAt, &run.CreatedAt)
}

func (r *Repository) GetRunByIdempotencyKey(ctx context.Context, key string) (*SplitRun, error) {
	run := &SplitRun{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, wallet_id, trigger_type, COALESCE(trigger_reference,''), status, total_amount_kobo, allocated_amount_kobo, remainder_amount_kobo, currency, COALESCE(error_message,''), created_at, completed_at
		FROM split_runs WHERE idempotency_key=$1
	`, key).Scan(&run.ID, &run.UserID, &run.WalletID, &run.TriggerType, &run.TriggerReference, &run.Status, &run.TotalAmountKobo, &run.AllocatedAmountKobo, &run.RemainderAmountKobo, &run.Currency, &run.ErrorMessage, &run.CreatedAt, &run.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (r *Repository) GetRun(ctx context.Context, userID, id uuid.UUID) (*SplitRun, error) {
	run := &SplitRun{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, wallet_id, trigger_type, COALESCE(trigger_reference,''), status, total_amount_kobo, allocated_amount_kobo, remainder_amount_kobo, currency, COALESCE(error_message,''), created_at, completed_at
		FROM split_runs WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&run.ID, &run.UserID, &run.WalletID, &run.TriggerType, &run.TriggerReference, &run.Status, &run.TotalAmountKobo, &run.AllocatedAmountKobo, &run.RemainderAmountKobo, &run.Currency, &run.ErrorMessage, &run.CreatedAt, &run.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (r *Repository) ListRuns(ctx context.Context, userID uuid.UUID, limit, offset int) ([]SplitRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, wallet_id, trigger_type, COALESCE(trigger_reference,''), status, total_amount_kobo, allocated_amount_kobo, remainder_amount_kobo, currency, COALESCE(error_message,''), created_at, completed_at
		FROM split_runs WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2 OFFSET $3
	`, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SplitRun
	for rows.Next() {
		var run SplitRun
		if err := rows.Scan(&run.ID, &run.UserID, &run.WalletID, &run.TriggerType, &run.TriggerReference, &run.Status, &run.TotalAmountKobo, &run.AllocatedAmountKobo, &run.RemainderAmountKobo, &run.Currency, &run.ErrorMessage, &run.CreatedAt, &run.CompletedAt); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (r *Repository) DestinationHasRule(ctx context.Context, userID uuid.UUID, kind string, destinationID uuid.UUID) (bool, error) {
	var exists bool
	var q string
	switch kind {
	case "beneficiary":
		q = `SELECT EXISTS(SELECT 1 FROM split_rules WHERE user_id=$1 AND beneficiary_id=$2)`
	case "savings_wallet":
		q = `SELECT EXISTS(SELECT 1 FROM split_rules WHERE user_id=$1 AND savings_wallet_id=$2)`
	default:
		return false, fmt.Errorf("unsupported destination type")
	}
	err := r.pool.QueryRow(ctx, q, userID, destinationID).Scan(&exists)
	return exists, err
}

func (r *Repository) DestinationBelongsToUser(ctx context.Context, userID, destinationID uuid.UUID, kind string) (bool, error) {
	var exists bool
	var q string
	switch kind {
	case "beneficiary":
		q = `SELECT EXISTS(SELECT 1 FROM beneficiaries WHERE id=$1 AND user_id=$2 AND is_active=true)`
	case "savings_wallet":
		q = `SELECT EXISTS(SELECT 1 FROM wallets WHERE id=$1 AND user_id=$2 AND type='savings' AND status='active')`
	default:
		return false, fmt.Errorf("unsupported destination type")
	}
	err := r.pool.QueryRow(ctx, q, destinationID, userID).Scan(&exists)
	return exists, err
}
