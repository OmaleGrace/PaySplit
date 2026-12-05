package beneficiary

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) Create(ctx context.Context, b *Beneficiary) error {
	return r.pool.QueryRow(ctx, `
		INSERT INTO beneficiaries (user_id, name, relationship, bank_name, bank_code, account_number, account_name, paystack_recipient_code, is_active)
		VALUES ($1,$2,NULLIF($3,''),$4,$5,$6,$7,NULLIF($8,''),$9)
		RETURNING id, created_at, updated_at
	`, b.UserID, b.Name, b.Relationship, b.BankName, b.BankCode, b.AccountNumber, b.AccountName, b.PaystackRecipientCode, b.IsActive).
		Scan(&b.ID, &b.CreatedAt, &b.UpdatedAt)
}

func (r *Repository) ListByUser(ctx context.Context, userID uuid.UUID) ([]Beneficiary, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, name, COALESCE(relationship,''), bank_name, bank_code, account_number, account_name, COALESCE(paystack_recipient_code,''), is_active, created_at, updated_at
		FROM beneficiaries WHERE user_id=$1 ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Beneficiary
	for rows.Next() {
		var b Beneficiary
		if err := rows.Scan(&b.ID, &b.UserID, &b.Name, &b.Relationship, &b.BankName, &b.BankCode, &b.AccountNumber, &b.AccountName, &b.PaystackRecipientCode, &b.IsActive, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Repository) GetByID(ctx context.Context, userID, id uuid.UUID) (*Beneficiary, error) {
	b := &Beneficiary{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, name, COALESCE(relationship,''), bank_name, bank_code, account_number, account_name, COALESCE(paystack_recipient_code,''), is_active, created_at, updated_at
		FROM beneficiaries WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&b.ID, &b.UserID, &b.Name, &b.Relationship, &b.BankName, &b.BankCode, &b.AccountNumber, &b.AccountName, &b.PaystackRecipientCode, &b.IsActive, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (r *Repository) Update(ctx context.Context, userID, id uuid.UUID, req UpdateRequest) (*Beneficiary, error) {
	b, err := r.GetByID(ctx, userID, id)
	if err != nil || b == nil {
		return b, err
	}
	if req.Name != nil {
		b.Name = *req.Name
	}
	if req.Relationship != nil {
		b.Relationship = *req.Relationship
	}
	if req.IsActive != nil {
		b.IsActive = *req.IsActive
	}
	err = r.pool.QueryRow(ctx, `
		UPDATE beneficiaries SET name=$3, relationship=NULLIF($4,''), is_active=$5
		WHERE id=$1 AND user_id=$2
		RETURNING updated_at
	`, id, userID, b.Name, b.Relationship, b.IsActive).Scan(&b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (r *Repository) Delete(ctx context.Context, userID, id uuid.UUID) (bool, error) {
	ct, err := r.pool.Exec(ctx, `DELETE FROM beneficiaries WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

func (r *Repository) SetRecipientCode(ctx context.Context, id uuid.UUID, code string) error {
	_, err := r.pool.Exec(ctx, `UPDATE beneficiaries SET paystack_recipient_code=$2 WHERE id=$1`, id, code)
	return err
}
