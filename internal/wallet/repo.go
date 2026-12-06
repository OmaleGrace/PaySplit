package wallet

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) Create(ctx context.Context, w *Wallet) error {
	return r.pool.QueryRow(ctx, `
		INSERT INTO wallets (user_id, name, type, currency, status, ledger_account_id)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING id, created_at, updated_at
	`, w.UserID, w.Name, w.Type, w.Currency, w.Status, w.LedgerAccountID).Scan(&w.ID, &w.CreatedAt, &w.UpdatedAt)
}

func (r *Repository) GetByID(ctx context.Context, userID, id uuid.UUID) (*Wallet, error) {
	w := &Wallet{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, name, type, currency, status, ledger_account_id, created_at, updated_at
		FROM wallets WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&w.ID, &w.UserID, &w.Name, &w.Type, &w.Currency, &w.Status, &w.LedgerAccountID, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (r *Repository) GetByIDForUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Wallet, error) {
	w := &Wallet{}
	err := tx.QueryRow(ctx, `
		SELECT id, user_id, name, type, currency, status, ledger_account_id, created_at, updated_at
		FROM wallets WHERE id=$1 FOR UPDATE
	`, id).Scan(&w.ID, &w.UserID, &w.Name, &w.Type, &w.Currency, &w.Status, &w.LedgerAccountID, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (r *Repository) ListByUser(ctx context.Context, userID uuid.UUID) ([]Wallet, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, name, type, currency, status, ledger_account_id, created_at, updated_at
		FROM wallets WHERE user_id=$1 ORDER BY (type='main') DESC, created_at ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wallet
	for rows.Next() {
		var w Wallet
		if err := rows.Scan(&w.ID, &w.UserID, &w.Name, &w.Type, &w.Currency, &w.Status, &w.LedgerAccountID, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (r *Repository) GetMainByUser(ctx context.Context, userID uuid.UUID) (*Wallet, error) {
	w := &Wallet{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, name, type, currency, status, ledger_account_id, created_at, updated_at
		FROM wallets WHERE user_id=$1 AND type='main' ORDER BY created_at ASC LIMIT 1
	`, userID).Scan(&w.ID, &w.UserID, &w.Name, &w.Type, &w.Currency, &w.Status, &w.LedgerAccountID, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (r *Repository) ListStatement(ctx context.Context, ledgerAccountID uuid.UUID, limit, offset int, from, to *time.Time) ([]WalletStatementEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q := `
		SELECT le.id, le.ledger_transaction_id, le.direction, le.amount_kobo, le.balance_after_kobo,
		       lt.kind, COALESCE(lt.description,''), lt.reference, lt.status, le.created_at
		FROM ledger_entries le
		JOIN ledger_transactions lt ON lt.id = le.ledger_transaction_id
		WHERE le.account_id=$1`
	args := []any{ledgerAccountID}
	n := 2
	if from != nil {
		q += ` AND le.created_at >= $` + itoa(n)
		args = append(args, *from)
		n++
	}
	if to != nil {
		q += ` AND le.created_at <= $` + itoa(n)
		args = append(args, *to)
		n++
	}
	q += ` ORDER BY le.created_at DESC LIMIT $` + itoa(n) + ` OFFSET $` + itoa(n+1)
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WalletStatementEntry
	for rows.Next() {
		var e WalletStatementEntry
		if err := rows.Scan(&e.ID, &e.TransactionID, &e.Direction, &e.AmountKobo, &e.BalanceAfterKobo, &e.Kind, &e.Description, &e.Reference, &e.Status, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func itoa(n int) string {
	// small int to string
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (r *Repository) Update(ctx context.Context, userID, walletID uuid.UUID, name string, status WalletStatus) error {
	tag, err := r.pool.Exec(ctx, `UPDATE wallets SET name=$3,status=$4,updated_at=NOW() WHERE id=$1 AND user_id=$2`, walletID, userID, name, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
