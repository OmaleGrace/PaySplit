package beneficiary

import (
	"time"

	"github.com/google/uuid"
)

type Beneficiary struct {
	ID                    uuid.UUID `json:"id"`
	UserID                uuid.UUID `json:"user_id"`
	Name                  string    `json:"name"`
	Relationship          string    `json:"relationship,omitempty"`
	BankName              string    `json:"bank_name"`
	BankCode              string    `json:"bank_code"`
	AccountNumber         string    `json:"account_number"`
	AccountName           string    `json:"account_name"`
	PaystackRecipientCode string    `json:"paystack_recipient_code,omitempty"`
	IsActive              bool      `json:"is_active"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type CreateRequest struct {
	Name          string `json:"name"`
	Relationship  string `json:"relationship"`
	BankName      string `json:"bank_name"`
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"` // optional if resolved
}

type UpdateRequest struct {
	Name         *string `json:"name"`
	Relationship *string `json:"relationship"`
	IsActive     *bool   `json:"is_active"`
}

type ResolveAccountRequest struct {
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
}
