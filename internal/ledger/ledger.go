package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AccountType string
type EntryDirection string
type TxStatus string

const (
	AccountAsset     AccountType = "asset"
	AccountLiability AccountType = "liability"
	AccountEquity    AccountType = "equity"
	AccountRevenue   AccountType = "revenue"
	AccountExpense   AccountType = "expense"

	Debit  EntryDirection = "debit"
	Credit EntryDirection = "credit"

	TxPending    TxStatus = "pending"
	TxSuccessful TxStatus = "successful"
	TxFailed     TxStatus = "failed"
	TxReversed   TxStatus = "reversed"
)

type Account struct {
	ID        uuid.UUID   `json:"id"`
	UserID    *uuid.UUID  `json:"user_id,omitempty"`
	Name      string      `json:"name"`
	Type      AccountType `json:"type"`
	Currency  string      `json:"currency"`
	IsSystem  bool        `json:"is_system"`
	CreatedAt time.Time   `json:"created_at"`
}

type Transaction struct {
	ID              uuid.UUID       `json:"id"`
	Reference       string          `json:"reference"`
	IdempotencyKey  *string         `json:"idempotency_key,omitempty"`
	Kind            string          `json:"kind"`
	Description     string          `json:"description,omitempty"`
	Status          TxStatus        `json:"status"`
	Currency        string          `json:"currency"`
	TotalAmountKobo int64           `json:"total_amount_kobo"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	SourceProvider  string          `json:"source_provider,omitempty"`
	SourceReference string          `json:"source_reference,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type Entry struct {
	ID                  uuid.UUID      `json:"id"`
	LedgerTransactionID uuid.UUID      `json:"ledger_transaction_id"`
	AccountID           uuid.UUID      `json:"account_id"`
	Direction           EntryDirection `json:"direction"`
	AmountKobo          int64          `json:"amount_kobo"`
	BalanceAfterKobo    *int64         `json:"balance_after_kobo,omitempty"`
	CreatedAt           time.Time      `json:"created_at"`
}

type EntryInput struct {
	AccountID  uuid.UUID
	Direction  EntryDirection
	AmountKobo int64
}

type CreateTransactionInput struct {
	Reference       string
	IdempotencyKey  *string
	Kind            string
	Description     string
	Currency        string
	TotalAmountKobo int64
	Metadata        any
	SourceProvider  string
	SourceReference string
	Status          TxStatus
	Entries         []EntryInput
}

var ErrImbalanced = errors.New("ledger entries are not balanced")
var ErrNoEntries = errors.New("ledger transaction requires entries")
var ErrInvalidAmount = errors.New("invalid amount")

type Service struct {
	pool *pgxpool.Pool
}

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

func (s *Service) CreateAccount(ctx context.Context, userID *uuid.UUID, name string, accountType AccountType, currency string, isSystem bool) (*Account, error) {
	if currency == "" {
		currency = "NGN"
	}
	a := &Account{}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ledger_accounts (user_id, name, account_type, currency, is_system)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, user_id, name, account_type, currency, is_system, created_at
	`, userID, name, accountType, currency, isSystem).Scan(&a.ID, &a.UserID, &a.Name, &a.Type, &a.Currency, &a.IsSystem, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Service) GetOrCreateSystemAccount(ctx context.Context, name string, accountType AccountType, currency string) (*Account, error) {
	a := &Account{}
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, name, account_type, currency, is_system, created_at
		FROM ledger_accounts WHERE user_id IS NULL AND name=$1 AND currency=$2
	`, name, currency).Scan(&a.ID, &a.UserID, &a.Name, &a.Type, &a.Currency, &a.IsSystem, &a.CreatedAt)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return s.CreateAccount(ctx, nil, name, accountType, currency, true)
}

func (s *Service) GetOrCreateUserAccount(ctx context.Context, userID uuid.UUID, name string, accountType AccountType, currency string) (*Account, error) {
	a := &Account{}
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, name, account_type, currency, is_system, created_at
		FROM ledger_accounts WHERE user_id=$1 AND name=$2 AND currency=$3
	`, userID, name, currency).Scan(&a.ID, &a.UserID, &a.Name, &a.Type, &a.Currency, &a.IsSystem, &a.CreatedAt)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return s.CreateAccount(ctx, &userID, name, accountType, currency, false)
}

func (s *Service) GetAccountBalance(ctx context.Context, accountID uuid.UUID) (int64, error) {
	// For asset/expense accounts: debit increases, credit decreases.
	// For liability/equity/revenue: credit increases, debit decreases.
	var acctType AccountType
	err := s.pool.QueryRow(ctx, `SELECT account_type FROM ledger_accounts WHERE id=$1`, accountID).Scan(&acctType)
	if err != nil {
		return 0, err
	}
	var balance int64
	err = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE
			WHEN direction='debit' AND $2 IN ('asset','expense') THEN amount_kobo
			WHEN direction='credit' AND $2 IN ('asset','expense') THEN -amount_kobo
			WHEN direction='credit' AND $2 IN ('liability','equity','revenue') THEN amount_kobo
			WHEN direction='debit' AND $2 IN ('liability','equity','revenue') THEN -amount_kobo
			ELSE 0 END), 0)
		FROM ledger_entries e
		JOIN ledger_transactions t ON t.id = e.ledger_transaction_id
		WHERE e.account_id=$1 AND t.status IN ('pending','successful','reversed')
	`, accountID, string(acctType)).Scan(&balance)
	return balance, err
}

// PostTransaction creates a balanced ledger transaction and its entries atomically.
// It locks account rows (via ledger_accounts) in a consistent order to reduce race conditions.
func (s *Service) PostTransaction(ctx context.Context, in CreateTransactionInput) (*Transaction, error) {
	if len(in.Entries) == 0 {
		return nil, ErrNoEntries
	}
	var debit, credit int64
	seen := map[uuid.UUID]bool{}
	for _, e := range in.Entries {
		if e.AmountKobo <= 0 {
			return nil, ErrInvalidAmount
		}
		if e.Direction != Debit && e.Direction != Credit {
			return nil, fmt.Errorf("invalid entry direction")
		}
		seen[e.AccountID] = true
		if e.Direction == Debit {
			debit += e.AmountKobo
		} else {
			credit += e.AmountKobo
		}
	}
	if debit != credit {
		return nil, fmt.Errorf("%w: debit=%d credit=%d", ErrImbalanced, debit, credit)
	}
	if in.TotalAmountKobo < 0 {
		return nil, ErrInvalidAmount
	}
	if in.Currency == "" {
		in.Currency = "NGN"
	}
	if in.Status == "" {
		in.Status = TxSuccessful
	}
	if in.Reference == "" {
		in.Reference = "ltx_" + uuid.New().String()
	}

	metaJSON, _ := json.Marshal(in.Metadata)
	var out Transaction
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// lock involved accounts in deterministic order
		accountIDs := make([]uuid.UUID, 0, len(seen))
		for id := range seen {
			accountIDs = append(accountIDs, id)
		}
		sortUUIDs(accountIDs)
		for _, id := range accountIDs {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1::text))`, id.String()); err != nil {
				return err
			}
		}

		// idempotency: if idempotency_key exists, return existing
		if in.IdempotencyKey != nil && *in.IdempotencyKey != "" {
			err := tx.QueryRow(ctx, `SELECT id, reference, idempotency_key, kind, COALESCE(description,''), status, currency, total_amount_kobo, metadata, COALESCE(source_provider,''), COALESCE(source_reference,''), created_at, updated_at
				FROM ledger_transactions WHERE idempotency_key=$1`, *in.IdempotencyKey).
				Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.Kind, &out.Description, &out.Status, &out.Currency, &out.TotalAmountKobo, &out.Metadata, &out.SourceProvider, &out.SourceReference, &out.CreatedAt, &out.UpdatedAt)
			if err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		err := tx.QueryRow(ctx, `
			INSERT INTO ledger_transactions (reference, idempotency_key, kind, description, status, currency, total_amount_kobo, metadata, source_provider, source_reference)
			VALUES ($1, NULLIF($2,''), $3, NULLIF($4,''), $5, $6, $7, $8::jsonb, NULLIF($9,''), NULLIF($10,''))
			RETURNING id, reference, idempotency_key, kind, COALESCE(description,''), status, currency, total_amount_kobo, metadata, COALESCE(source_provider,''), COALESCE(source_reference,''), created_at, updated_at
		`, in.Reference, strPtrVal(in.IdempotencyKey), in.Kind, in.Description, in.Status, in.Currency, in.TotalAmountKobo, nullJSON(metaJSON), in.SourceProvider, in.SourceReference).
			Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.Kind, &out.Description, &out.Status, &out.Currency, &out.TotalAmountKobo, &out.Metadata, &out.SourceProvider, &out.SourceReference, &out.CreatedAt, &out.UpdatedAt)
		if err != nil {
			return err
		}

		for _, e := range in.Entries {
			// compute balance after within tx for visibility (best-effort informational)
			var acctType string
			if err := tx.QueryRow(ctx, `SELECT account_type FROM ledger_accounts WHERE id=$1`, e.AccountID).Scan(&acctType); err != nil {
				return err
			}
			var bal int64
			if err := tx.QueryRow(ctx, `
				SELECT COALESCE(SUM(CASE
					WHEN direction='debit' AND $2 IN ('asset','expense') THEN amount_kobo
					WHEN direction='credit' AND $2 IN ('asset','expense') THEN -amount_kobo
					WHEN direction='credit' AND $2 IN ('liability','equity','revenue') THEN amount_kobo
					WHEN direction='debit' AND $2 IN ('liability','equity','revenue') THEN -amount_kobo
					ELSE 0 END), 0)
				FROM ledger_entries le
				JOIN ledger_transactions lt ON lt.id = le.ledger_transaction_id
				WHERE le.account_id=$1 AND lt.status IN ('pending','successful','reversed')
			`, e.AccountID, acctType).Scan(&bal); err != nil {
				return err
			}
			// apply this entry
			balAfter := applyBalance(bal, acctType, e.Direction, e.AmountKobo)
			if _, err := tx.Exec(ctx, `
				INSERT INTO ledger_entries (ledger_transaction_id, account_id, direction, amount_kobo, balance_after_kobo)
				VALUES ($1,$2,$3,$4,$5)
			`, out.ID, e.AccountID, e.Direction, e.AmountKobo, balAfter); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) UpdateTransactionStatus(ctx context.Context, txID uuid.UUID, status TxStatus) error {
	_, err := s.pool.Exec(ctx, `UPDATE ledger_transactions SET status=$2 WHERE id=$1`, txID, status)
	return err
}

func (s *Service) GetTransactionByReference(ctx context.Context, reference string) (*Transaction, error) {
	t := &Transaction{}
	err := s.pool.QueryRow(ctx, `
		SELECT id, reference, idempotency_key, kind, COALESCE(description,''), status, currency, total_amount_kobo, metadata, COALESCE(source_provider,''), COALESCE(source_reference,''), created_at, updated_at
		FROM ledger_transactions WHERE reference=$1
	`, reference).Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.Kind, &t.Description, &t.Status, &t.Currency, &t.TotalAmountKobo, &t.Metadata, &t.SourceProvider, &t.SourceReference, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Service) GetTransactionBySource(ctx context.Context, provider, sourceRef string) (*Transaction, error) {
	t := &Transaction{}
	err := s.pool.QueryRow(ctx, `
		SELECT id, reference, idempotency_key, kind, COALESCE(description,''), status, currency, total_amount_kobo, metadata, COALESCE(source_provider,''), COALESCE(source_reference,''), created_at, updated_at
		FROM ledger_transactions WHERE source_provider=$1 AND source_reference=$2
		ORDER BY created_at DESC LIMIT 1
	`, provider, sourceRef).Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.Kind, &t.Description, &t.Status, &t.Currency, &t.TotalAmountKobo, &t.Metadata, &t.SourceProvider, &t.SourceReference, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Service) ListAccountEntries(ctx context.Context, accountID uuid.UUID, limit, offset int) ([]Entry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, ledger_transaction_id, account_id, direction, amount_kobo, balance_after_kobo, created_at
		FROM ledger_entries WHERE account_id=$1 ORDER BY created_at DESC LIMIT $2 OFFSET $3
	`, accountID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.LedgerTransactionID, &e.AccountID, &e.Direction, &e.AmountKobo, &e.BalanceAfterKobo, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func applyBalance(current int64, acctType string, dir EntryDirection, amount int64) int64 {
	switch acctType {
	case "asset", "expense":
		if dir == Debit {
			return current + amount
		}
		return current - amount
	default: // liability, equity, revenue
		if dir == Credit {
			return current + amount
		}
		return current - amount
	}
}

func sortUUIDs(ids []uuid.UUID) {
	// simple insertion sort (small N)
	for i := 1; i < len(ids); i++ {
		j := i
		for j > 0 && ids[j].String() < ids[j-1].String() {
			ids[j], ids[j-1] = ids[j-1], ids[j]
			j--
		}
	}
}

func strPtrVal(s *string) string {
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
