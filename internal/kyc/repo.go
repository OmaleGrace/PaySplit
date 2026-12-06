package kyc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is everything the KYC service needs from persistence. *Repository implements it;
// tests use an in-memory fake. Every session query is scoped by user id where a user is involved.
type Store interface {
	UpsertRecord(ctx context.Context, rec *Record, idNumberHash string, providerResponse []byte) (bool, error)
	ListByUser(ctx context.Context, userID uuid.UUID) ([]Record, error)
	InsertEvent(ctx context.Context, userID uuid.UUID, kycRecordID *uuid.UUID, eventType, status string, details any) error
	ListEvents(ctx context.Context, userID uuid.UUID, limit int) ([]VerificationEvent, error)
	UserProfile(ctx context.Context, userID uuid.UUID) (fullName, email string, err error)

	ExpireStaleSessions(ctx context.Context, userID uuid.UUID) error
	GetPendingSession(ctx context.Context, userID uuid.UUID) (*Session, error)
	CreatePendingSession(ctx context.Context, s *Session) (bool, error)
	AttachProviderSession(ctx context.Context, id uuid.UUID, providerSessionID, url string, expiresAt *time.Time) error
	FailSession(ctx context.Context, id uuid.UUID, reason string) error
	GetSession(ctx context.Context, userID, id uuid.UUID) (*Session, error)
	FindSessionByProvider(ctx context.Context, providerSessionID, reference string) (*Session, error)
	ListSessions(ctx context.Context, userID uuid.UUID, limit int) ([]Session, error)
	FinalizeSession(ctx context.Context, in FinalizeInput) (bool, *Record, error)

	ClaimWebhookEvent(ctx context.Context, eventType, eventKey string, payload []byte, headers map[string]string) (bool, error)
	FinishWebhookEvent(ctx context.Context, eventKey, status, errMsg string) error
}

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

var _ Store = (*Repository)(nil)

const recordColumns = `id, user_id, provider, verification_type, id_number_last4, COALESCE(id_number_masked,''),
	COALESCE(first_name,''), COALESCE(last_name,''), date_of_birth, status, tier,
	COALESCE(provider_reference,''), COALESCE(failure_reason,''), verified_at, created_at, updated_at`

func scanRecord(row pgx.Row, rec *Record) error {
	return row.Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.VerificationType, &rec.IDNumberLast4, &rec.IDNumberMasked,
		&rec.FirstName, &rec.LastName, &rec.DateOfBirth, &rec.Status, &rec.Tier,
		&rec.ProviderReference, &rec.FailureReason, &rec.VerifiedAt, &rec.CreatedAt, &rec.UpdatedAt)
}

// upsertRecordTx writes a kyc_records row without ever weakening an existing verification:
//   - a verified record is only replaced by another verified record of equal or higher tier;
//   - when a record from a different provider is replaced, its old values are kept in kyc_verification_events.
//
// It reports whether the row was written.
func upsertRecordTx(ctx context.Context, tx pgx.Tx, rec *Record, idNumberHash string, providerResponse []byte, sessionID *uuid.UUID) (bool, error) {
	var oldProvider, oldStatus, oldRef string
	var oldTier int
	var oldID uuid.UUID
	hadOld := true
	err := tx.QueryRow(ctx, `SELECT id, provider, status::text, tier, COALESCE(provider_reference,'')
		FROM kyc_records WHERE user_id=$1 AND verification_type=$2 FOR UPDATE`, rec.UserID, rec.VerificationType).
		Scan(&oldID, &oldProvider, &oldStatus, &oldTier, &oldRef)
	if errors.Is(err, pgx.ErrNoRows) {
		hadOld = false
	} else if err != nil {
		return false, err
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO kyc_records (user_id, provider, verification_type, id_number_hash, id_number_last4, id_number_masked,
			first_name, last_name, date_of_birth, status, tier, provider_reference, provider_response, failure_reason, verified_at, session_id)
		VALUES ($1,$2,$3,NULLIF($4,''),$5,NULLIF($6,''),NULLIF($7,''),NULLIF($8,''),$9,$10,$11,NULLIF($12,''),$13::jsonb,NULLIF($14,''),$15,$16)
		ON CONFLICT (user_id, verification_type) DO UPDATE SET
			provider=EXCLUDED.provider,
			id_number_hash=EXCLUDED.id_number_hash,
			id_number_last4=EXCLUDED.id_number_last4,
			id_number_masked=EXCLUDED.id_number_masked,
			first_name=COALESCE(EXCLUDED.first_name, kyc_records.first_name),
			last_name=COALESCE(EXCLUDED.last_name, kyc_records.last_name),
			date_of_birth=COALESCE(EXCLUDED.date_of_birth, kyc_records.date_of_birth),
			status=EXCLUDED.status,
			tier=EXCLUDED.tier,
			provider_reference=EXCLUDED.provider_reference,
			provider_response=EXCLUDED.provider_response,
			failure_reason=EXCLUDED.failure_reason,
			verified_at=EXCLUDED.verified_at,
			session_id=EXCLUDED.session_id
		WHERE kyc_records.status <> 'verified'
		   OR (EXCLUDED.status = 'verified' AND EXCLUDED.tier >= kyc_records.tier)
		RETURNING id, created_at, updated_at`,
		rec.UserID, rec.Provider, rec.VerificationType, idNumberHash, rec.IDNumberLast4, rec.IDNumberMasked,
		rec.FirstName, rec.LastName, rec.DateOfBirth, rec.Status, rec.Tier, rec.ProviderReference,
		nullJSON(providerResponse), rec.FailureReason, rec.VerifiedAt, sessionID).
		Scan(&rec.ID, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // existing verification is stronger; keep it
	}
	if err != nil {
		return false, err
	}
	if hadOld && oldProvider != rec.Provider {
		b, _ := json.Marshal(map[string]any{"provider": oldProvider, "status": oldStatus, "tier": oldTier, "provider_reference": oldRef})
		if _, err := tx.Exec(ctx, `INSERT INTO kyc_verification_events (user_id, kyc_record_id, event_type, status, details)
			VALUES ($1,$2,'kyc.record_superseded',$3,$4::jsonb)`, rec.UserID, rec.ID, oldStatus, string(b)); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (r *Repository) UpsertRecord(ctx context.Context, rec *Record, idNumberHash string, providerResponse []byte) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	applied, err := upsertRecordTx(ctx, tx, rec, idNumberHash, providerResponse, nil)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return applied, nil
}

func (r *Repository) ListByUser(ctx context.Context, userID uuid.UUID) ([]Record, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+recordColumns+` FROM kyc_records WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var rec Record
		if err := scanRecord(rows, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *Repository) GetByUserAndType(ctx context.Context, userID uuid.UUID, vtype string) (*Record, error) {
	rec := &Record{}
	err := scanRecord(r.pool.QueryRow(ctx, `SELECT `+recordColumns+` FROM kyc_records WHERE user_id=$1 AND verification_type=$2`, userID, vtype), rec)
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

func (r *Repository) UserProfile(ctx context.Context, userID uuid.UUID) (string, string, error) {
	var name, email string
	err := r.pool.QueryRow(ctx, `SELECT full_name, email FROM users WHERE id=$1`, userID).Scan(&name, &email)
	return name, email, err
}

// ---- sessions ----

const sessionColumns = `id, user_id, provider, COALESCE(provider_session_id,''), reference, status, COALESCE(outcome,''),
	id_types, COALESCE(id_type,''), COALESCE(id_number_masked,''), COALESCE(provider_verification_id,''),
	COALESCE(face_match_status,''), face_match_score, COALESCE(liveness_status,''), COALESCE(session_url,''),
	tier_granted, COALESCE(failure_reason,''), expires_at, completed_at, created_at, updated_at`

func scanSession(row pgx.Row, s *Session) error {
	var status string
	err := row.Scan(&s.ID, &s.UserID, &s.Provider, &s.ProviderSessionID, &s.Reference, &status, &s.Outcome,
		&s.IDTypes, &s.IDType, &s.IDNumberMasked, &s.ProviderVerificationID,
		&s.FaceMatchStatus, &s.FaceMatchScore, &s.LivenessStatus, &s.VerificationURL,
		&s.TierGranted, &s.FailureReason, &s.ExpiresAt, &s.CompletedAt, &s.CreatedAt, &s.UpdatedAt)
	s.Status = SessionStatus(status)
	return err
}

// ExpireStaleSessions closes pending sessions that ran out of time, or that were never attached to a
// provider session (a crash between "insert" and "Bytid answered").
func (r *Repository) ExpireStaleSessions(ctx context.Context, userID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `UPDATE kyc_sessions
		SET status='expired', session_url=NULL, completed_at=NOW(), failure_reason='session expired'
		WHERE user_id=$1 AND status='pending'
		  AND ((expires_at IS NOT NULL AND expires_at < NOW())
		       OR (provider_session_id IS NULL AND created_at < NOW() - INTERVAL '5 minutes'))`, userID)
	return err
}

func (r *Repository) GetPendingSession(ctx context.Context, userID uuid.UUID) (*Session, error) {
	s := &Session{}
	err := scanSession(r.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM kyc_sessions WHERE user_id=$1 AND status='pending'`, userID), s)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// CreatePendingSession inserts a pending session. It returns false (and no error) when the user
// already has a pending one, which the partial unique index enforces even under concurrency.
func (r *Repository) CreatePendingSession(ctx context.Context, s *Session) (bool, error) {
	err := r.pool.QueryRow(ctx, `INSERT INTO kyc_sessions (user_id, provider, reference, id_types)
		VALUES ($1,$2,$3,$4) RETURNING id, status, created_at, updated_at`,
		s.UserID, s.Provider, s.Reference, s.IDTypes).Scan(&s.ID, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (r *Repository) AttachProviderSession(ctx context.Context, id uuid.UUID, providerSessionID, url string, expiresAt *time.Time) error {
	_, err := r.pool.Exec(ctx, `UPDATE kyc_sessions
		SET provider_session_id=COALESCE(provider_session_id, $2), session_url=$3, expires_at=$4
		WHERE id=$1 AND status='pending'`, id, providerSessionID, url, expiresAt)
	return err
}

func (r *Repository) FailSession(ctx context.Context, id uuid.UUID, reason string) error {
	_, err := r.pool.Exec(ctx, `UPDATE kyc_sessions
		SET status='failed', session_url=NULL, completed_at=NOW(), failure_reason=$2
		WHERE id=$1 AND status='pending'`, id, reason)
	return err
}

func (r *Repository) GetSession(ctx context.Context, userID, id uuid.UUID) (*Session, error) {
	s := &Session{}
	err := scanSession(r.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM kyc_sessions WHERE id=$1 AND user_id=$2`, id, userID), s)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (r *Repository) FindSessionByProvider(ctx context.Context, providerSessionID, reference string) (*Session, error) {
	s := &Session{}
	err := scanSession(r.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM kyc_sessions
		WHERE provider='bytid' AND ((provider_session_id IS NOT NULL AND provider_session_id=$1) OR reference=$2) LIMIT 1`,
		providerSessionID, reference), s)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (r *Repository) ListSessions(ctx context.Context, userID uuid.UUID, limit int) ([]Session, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := r.pool.Query(ctx, `SELECT `+sessionColumns+` FROM kyc_sessions WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		if err := scanSession(rows, &s); err != nil {
			return nil, err
		}
		if s.Status != SessionPending {
			s.VerificationURL = ""
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FinalizeSession applies a trusted provider result exactly once. Only a still-pending session can be
// finalised, so webhook retries, duplicate deliveries and a webhook racing a status poll are harmless:
// the loser gets applied=false and changes nothing.
func (r *Repository) FinalizeSession(ctx context.Context, in FinalizeInput) (bool, *Record, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `UPDATE kyc_sessions SET
			status=$3, outcome=NULLIF($4,''),
			provider_session_id=COALESCE(provider_session_id, NULLIF($5,'')),
			id_type=NULLIF($6,''), id_number_masked=NULLIF($7,''), provider_verification_id=NULLIF($8,''),
			face_match_status=NULLIF($9,''), face_match_score=$10, liveness_status=NULLIF($11,''),
			tier_granted=$12, failure_reason=NULLIF($13,''), provider_metadata=$14::jsonb,
			session_url=NULL, completed_at=NOW()
		WHERE id=$1 AND user_id=$2 AND status='pending'`,
		in.SessionID, in.UserID, string(in.Status), in.Outcome, in.ProviderSessionID, in.IDType, in.IDNumberMasked,
		in.ProviderVerificationID, in.FaceMatchStatus, in.FaceMatchScore, in.LivenessStatus,
		in.TierGranted, in.FailureReason, nullJSON(in.Metadata))
	if err != nil {
		return false, nil, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil, nil
	}

	var recID *uuid.UUID
	if in.Record != nil {
		sid := in.SessionID
		written, err := upsertRecordTx(ctx, tx, in.Record, "", in.Metadata, &sid)
		if err != nil {
			return false, nil, err
		}
		if written {
			id := in.Record.ID
			recID = &id
		} else {
			in.Record = nil
		}
	}
	details, _ := json.Marshal(map[string]any{
		"session_id": in.SessionID, "outcome": in.Outcome, "tier": in.TierGranted, "id_type": in.IDType,
		"face_match": in.FaceMatchStatus, "liveness": in.LivenessStatus, "reason": in.FailureReason,
	})
	if _, err := tx.Exec(ctx, `INSERT INTO kyc_verification_events (user_id, kyc_record_id, event_type, status, details)
		VALUES ($1,$2,'kyc.session',$3,$4::jsonb)`, in.UserID, recID, string(in.Status), string(details)); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, nil, err
	}
	return true, in.Record, nil
}

// ---- webhook events (shared webhook_events table, provider='bytid') ----

// ClaimWebhookEvent records a verified event and reports whether this call should process it.
// It returns false for events already processed or ignored, and for events another worker is
// handling right now. Events that failed, or were left half-handled for over two minutes by a
// crash, are claimed again so provider retries can finish the job.
func (r *Repository) ClaimWebhookEvent(ctx context.Context, eventType, eventKey string, payload []byte, headers map[string]string) (bool, error) {
	hb, _ := json.Marshal(headers)
	var id uuid.UUID
	err := r.pool.QueryRow(ctx, `
		INSERT INTO webhook_events (provider, event_type, event_key, signature_valid, payload, headers, status)
		VALUES ('bytid', $1, $2, TRUE, $3::jsonb, $4::jsonb, 'received')
		ON CONFLICT (provider, event_key) DO UPDATE
			SET status='received', error_message=NULL, received_at=NOW()
			WHERE webhook_events.status='failed'
			   OR (webhook_events.status='received' AND webhook_events.received_at < NOW() - INTERVAL '2 minutes')
		RETURNING id`, eventType, eventKey, string(payload), string(hb)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *Repository) FinishWebhookEvent(ctx context.Context, eventKey, status, errMsg string) error {
	if len(errMsg) > 500 {
		errMsg = errMsg[:500]
	}
	_, err := r.pool.Exec(ctx, `UPDATE webhook_events SET status=$2, error_message=NULLIF($3,''), processed_at=NOW()
		WHERE provider='bytid' AND event_key=$1`, eventKey, status, errMsg)
	return err
}

func nullJSON(b []byte) any {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return string(b)
}
