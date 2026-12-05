package kyc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) UpsertRecord(ctx context.Context, rec *Record, idNumberHash string, providerResponse []byte) error {
	var dob *time.Time = rec.DateOfBirth
	return r.pool.QueryRow(ctx, `
		INSERT INTO kyc_records (user_id, provider, verification_type, id_number_hash, id_number_last4, first_name, last_name, date_of_birth, status, tier, provider_reference, provider_response, failure_reason, verified_at)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''),$8,$9,$10,NULLIF($11,''),$12::jsonb,NULLIF($13,''),$14)
		ON CONFLICT (user_id, verification_type)
		DO UPDATE SET
			id_number_hash=EXCLUDED.id_number_hash,
			id_number_last4=EXCLUDED.id_number_last4,
			first_name=EXCLUDED.first_name,
			last_name=EXCLUDED.last_name,
			date_of_birth=EXCLUDED.date_of_birth,
			status=EXCLUDED.status,
			tier=EXCLUDED.tier,
			provider_reference=EXCLUDED.provider_reference,
			provider_response=EXCLUDED.provider_response,
			failure_reason=EXCLUDED.failure_reason,
			verified_at=EXCLUDED.verified_at
		RETURNING id, created_at, updated_at
	`, rec.UserID, rec.Provider, rec.VerificationType, idNumberHash, rec.IDNumberLast4, rec.FirstName, rec.LastName, dob, rec.Status, rec.Tier, rec.ProviderReference, nullJSON(providerResponse), rec.FailureReason, rec.VerifiedAt).
		Scan(&rec.ID, &rec.CreatedAt, &rec.UpdatedAt)
}

func (r *Repository) ListByUser(ctx context.Context, userID uuid.UUID) ([]Record, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, provider, verification_type, id_number_last4, COALESCE(first_name,''), COALESCE(last_name,''), date_of_birth, status, tier, COALESCE(provider_reference,''), COALESCE(failure_reason,''), verified_at, created_at, updated_at
		FROM kyc_records WHERE user_id=$1 ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var rec Record
		if err := rows.Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.VerificationType, &rec.IDNumberLast4, &rec.FirstName, &rec.LastName, &rec.DateOfBirth, &rec.Status, &rec.Tier, &rec.ProviderReference, &rec.FailureReason, &rec.VerifiedAt, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *Repository) GetByUserAndType(ctx context.Context, userID uuid.UUID, vtype string) (*Record, error) {
	rec := &Record{}
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, provider, verification_type, id_number_last4, COALESCE(first_name,''), COALESCE(last_name,''), date_of_birth, status, tier, COALESCE(provider_reference,''), COALESCE(failure_reason,''), verified_at, created_at, updated_at
		FROM kyc_records WHERE user_id=$1 AND verification_type=$2
	`, userID, vtype).Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.VerificationType, &rec.IDNumberLast4, &rec.FirstName, &rec.LastName, &rec.DateOfBirth, &rec.Status, &rec.Tier, &rec.ProviderReference, &rec.FailureReason, &rec.VerifiedAt, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rec, nil
}

func (r *Repository) InsertEvent(ctx context.Context, userID uuid.UUID, kycRecordID *uuid.UUID, eventType, status string, details any) error {
	b, _ := json.Marshal(details)
	_, err := r.pool.Exec(ctx, `
		INSERT INTO kyc_verification_events (user_id, kyc_record_id, event_type, status, details)
		VALUES ($1,$2,$3,$4,$5::jsonb)
	`, userID, kycRecordID, eventType, status, nullJSON(b))
	return err
}

func (r *Repository) ListEvents(ctx context.Context, userID uuid.UUID, limit int) ([]VerificationEvent, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, event_type, status, details, created_at
		FROM kyc_verification_events WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VerificationEvent
	for rows.Next() {
		var e VerificationEvent
		var details []byte
		if err := rows.Scan(&e.ID, &e.EventType, &e.Status, &details, &e.CreatedAt); err != nil {
			return nil, err
		}
		if len(details) > 0 {
			e.Details = json.RawMessage(details)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func nullJSON(b []byte) any {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return string(b)
}
