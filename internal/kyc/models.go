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
}

type VerificationEvent struct {
	ID        uuid.UUID `json:"id"`
	EventType string    `json:"event_type"`
	Status    string    `json:"status"`
	Details   any       `json:"details,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
