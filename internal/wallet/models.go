package wallet

import (
	"time"

	"github.com/google/uuid"
)

type WalletType string
type WalletStatus string

const (
	TypeMain    WalletType = "main"
	TypeSavings WalletType = "savings"

	StatusActive WalletStatus = "active"
	StatusFrozen WalletStatus = "frozen"
	StatusClosed WalletStatus = "closed"
)

type Wallet struct {
	ID              uuid.UUID    `json:"id"`
	UserID          uuid.UUID    `json:"user_id"`
	Name            string       `json:"name"`
	Type            WalletType   `json:"type"`
	Currency        string       `json:"currency"`
	Status          WalletStatus `json:"status"`
	LedgerAccountID uuid.UUID    `json:"ledger_account_id"`
	BalanceKobo     int64        `json:"balance_kobo"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

type CreateWalletRequest struct {
	Name     string     `json:"name"`
	Type     WalletType `json:"type"`
	Currency string     `json:"currency"`
}

type WalletStatementEntry struct {
	ID               uuid.UUID `json:"id"`
	TransactionID    uuid.UUID `json:"transaction_id"`
	Direction        string    `json:"direction"`
	AmountKobo       int64     `json:"amount_kobo"`
	BalanceAfterKobo *int64    `json:"balance_after_kobo,omitempty"`
	Kind             string    `json:"kind"`
	Description      string    `json:"description,omitempty"`
	Reference        string    `json:"reference"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
}

type UpdateWalletRequest struct {
	Name   *string       `json:"name"`
	Status *WalletStatus `json:"status"`
}
