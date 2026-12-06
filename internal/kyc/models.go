package kyc

import (
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusPending  Status = "pending"
	StatusVerified Status = "verified"
	StatusFailed   Status = "failed"
	StatusRejected Status = "rejected"
)

type VerificationType string

const (
	TypeNIN VerificationType = "nin"
	TypeBVN VerificationType = "bvn"
)

type Record struct {
	ID                uuid.UUID  `json:"id"`
	UserID            uuid.UUID  `json:"user_id"`
	Provider          string     `json:"provider"`
	VerificationType  string     `json:"verification_type"`
	IDNumberLast4     string     `json:"id_number_last4"`
	IDNumberMasked    string     `json:"id_number_masked,omitempty"`
	FirstName         string     `json:"first_name,omitempty"`
	LastName          string     `json:"last_name,omitempty"`
	DateOfBirth       *time.Time `json:"date_of_birth,omitempty"`
	Status            Status     `json:"status"`
	Tier              int        `json:"tier"`
	ProviderReference string     `json:"provider_reference,omitempty"`
	FailureReason     string     `json:"failure_reason,omitempty"`
	VerifiedAt        *time.Time `json:"verified_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type VerifyRequest struct {
	Type        string `json:"type"` // nin or bvn
	IDNumber    string `json:"id_number"`
	FirstName   string `json:"first_name,omitempty"`
	LastName    string `json:"last_name,omitempty"`
	DateOfBirth string `json:"date_of_birth,omitempty"` // YYYY-MM-DD
}

type StatusResponse struct {
	UserID          uuid.UUID `json:"user_id"`
	KYCStatus       Status    `json:"kyc_status"`
	Tier            int       `json:"tier"`
	DailyLimitKobo  int64     `json:"daily_limit_kobo"`
	SingleLimitKobo int64     `json:"single_limit_kobo"`
	Records         []Record  `json:"records"`
	Sessions        []Session `json:"sessions"`
}

type VerificationEvent struct {
	ID        uuid.UUID `json:"id"`
	EventType string    `json:"event_type"`
	Status    string    `json:"status"`
	Details   any       `json:"details,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Tier policy. Tier 1: the ID exists and the supplied details match the registry record.
// Tier 2: a hosted verification where a live selfie was face-matched to the ID photo.
const (
	TierIDLookup    = 1
	TierFaceMatched = 2
)

type SessionStatus string

const (
	SessionPending  SessionStatus = "pending"
	SessionVerified SessionStatus = "verified"
	SessionRejected SessionStatus = "rejected"
	SessionFailed   SessionStatus = "failed"
	SessionExpired  SessionStatus = "expired"
)

func (s SessionStatus) Terminal() bool { return s != SessionPending }

// Session is a hosted Bytid verification started by a PaySplit user.
type Session struct {
	ID                     uuid.UUID     `json:"id"`
	UserID                 uuid.UUID     `json:"-"`
	Provider               string        `json:"provider"`
	ProviderSessionID      string        `json:"provider_session_id,omitempty"`
	Reference              string        `json:"reference"`
	Status                 SessionStatus `json:"status"`
	Outcome                string        `json:"outcome,omitempty"`
	IDTypes                []string      `json:"id_types"`
	IDType                 string        `json:"id_type,omitempty"`
	IDNumberMasked         string        `json:"id_number_masked,omitempty"`
	ProviderVerificationID string        `json:"provider_verification_id,omitempty"`
	FaceMatchStatus        string        `json:"face_match_status,omitempty"`
	FaceMatchScore         *int          `json:"face_match_score,omitempty"`
	LivenessStatus         string        `json:"liveness_status,omitempty"`
	// VerificationURL is only ever returned to the owning user while the session is pending.
	VerificationURL string     `json:"verification_url,omitempty"`
	TierGranted     int        `json:"tier_granted"`
	FailureReason   string     `json:"failure_reason,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type StartSessionRequest struct {
	IDTypes []string `json:"id_types,omitempty"` // subset of ["nin","bvn"]; default both
}

// FinalizeInput is the trusted result of a session, applied atomically.
type FinalizeInput struct {
	SessionID              uuid.UUID
	UserID                 uuid.UUID
	Status                 SessionStatus
	Outcome                string
	ProviderSessionID      string
	IDType                 string
	IDNumberMasked         string
	ProviderVerificationID string
	FaceMatchStatus        string
	FaceMatchScore         *int
	LivenessStatus         string
	TierGranted            int
	FailureReason          string
	Metadata               []byte
	Record                 *Record // nil when no kyc_records row should be written
}
