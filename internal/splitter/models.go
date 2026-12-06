package splitter

import (
	"time"

	"github.com/google/uuid"
)

type RuleType string
type DestinationType string
type Frequency string

const (
	RulePercentage RuleType = "percentage"
	RuleFixed      RuleType = "fixed"
	RuleSavings    RuleType = "savings"

	DestBeneficiary   DestinationType = "beneficiary"
	DestSavingsWallet DestinationType = "savings_wallet"
	DestInternal      DestinationType = "internal"

	FreqOneOff  Frequency = "one_off"
	FreqDaily   Frequency = "daily"
	FreqWeekly  Frequency = "weekly"
	FreqMonthly Frequency = "monthly"
)

type SplitRule struct {
	ID                 uuid.UUID       `json:"id"`
	UserID             uuid.UUID       `json:"user_id"`
	Name               string          `json:"name"`
	RuleType           RuleType        `json:"rule_type"`
	DestinationType    DestinationType `json:"destination_type"`
	BeneficiaryID      *uuid.UUID      `json:"beneficiary_id,omitempty"`
	SavingsWalletID    *uuid.UUID      `json:"savings_wallet_id,omitempty"`
	PercentBPS         *int            `json:"percent_bps,omitempty"`
	FixedAmountKobo    *int64          `json:"fixed_amount_kobo,omitempty"`
	Priority           int             `json:"priority"`
	IsActive           bool            `json:"is_active"`
	PayCycleFrequency  Frequency       `json:"pay_cycle_frequency"`
	MinimumBalanceKobo int64           `json:"minimum_balance_kobo"`
	Currency           string          `json:"currency"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

type CreateRuleRequest struct {
	Name               string  `json:"name"`
	RuleType           string  `json:"rule_type"`
	DestinationType    string  `json:"destination_type"`
	BeneficiaryID      string  `json:"beneficiary_id"`
	SavingsWalletID    string  `json:"savings_wallet_id"`
	Percent            float64 `json:"percent"` // e.g. 10 for 10%
	FixedAmountKobo    int64   `json:"fixed_amount_kobo"`
	Priority           int     `json:"priority"`
	IsActive           *bool   `json:"is_active"`
	PayCycleFrequency  string  `json:"pay_cycle_frequency"`
	MinimumBalanceKobo int64   `json:"minimum_balance_kobo"`
	Currency           string  `json:"currency"`
}

type UpdateRuleRequest struct {
	Name               *string  `json:"name"`
	Percent            *float64 `json:"percent"`
	FixedAmountKobo    *int64   `json:"fixed_amount_kobo"`
	Priority           *int     `json:"priority"`
	IsActive           *bool    `json:"is_active"`
	PayCycleFrequency  *string  `json:"pay_cycle_frequency"`
	MinimumBalanceKobo *int64   `json:"minimum_balance_kobo"`
}

type PreviewRequest struct {
	AmountKobo int64  `json:"amount_kobo"`
	Currency   string `json:"currency"`
}

type Allocation struct {
	RuleID          uuid.UUID       `json:"rule_id"`
	RuleName        string          `json:"rule_name"`
	RuleType        RuleType        `json:"rule_type"`
	DestinationType DestinationType `json:"destination_type"`
	BeneficiaryID   *uuid.UUID      `json:"beneficiary_id,omitempty"`
	SavingsWalletID *uuid.UUID      `json:"savings_wallet_id,omitempty"`
	AmountKobo      int64           `json:"amount_kobo"`
	Priority        int             `json:"priority"`
}

type SkippedAllocation struct {
	RuleID              uuid.UUID `json:"rule_id"`
	RuleName            string    `json:"rule_name"`
	RequestedAmountKobo int64     `json:"requested_amount_kobo"`
	Reason              string    `json:"reason"`
}

type PreviewResponse struct {
	TotalAmountKobo     int64               `json:"total_amount_kobo"`
	AllocatedAmountKobo int64               `json:"allocated_amount_kobo"`
	RemainderAmountKobo int64               `json:"remainder_amount_kobo"`
	Currency            string              `json:"currency"`
	Allocations         []Allocation        `json:"allocations"`
	SkippedAllocations  []SkippedAllocation `json:"skipped_allocations,omitempty"`
	Warnings            []string            `json:"warnings,omitempty"`
}

type SplitRun struct {
	ID                  uuid.UUID  `json:"id"`
	UserID              uuid.UUID  `json:"user_id"`
	WalletID            uuid.UUID  `json:"wallet_id"`
	TriggerType         string     `json:"trigger_type"`
	TriggerReference    string     `json:"trigger_reference,omitempty"`
	Status              string     `json:"status"`
	TotalAmountKobo     int64      `json:"total_amount_kobo"`
	AllocatedAmountKobo int64      `json:"allocated_amount_kobo"`
	RemainderAmountKobo int64      `json:"remainder_amount_kobo"`
	Currency            string     `json:"currency"`
	ErrorMessage        string     `json:"error_message,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
}

type SplitRunItem struct {
	ID              uuid.UUID  `json:"id"`
	SplitRunID      uuid.UUID  `json:"split_run_id"`
	RuleID          *uuid.UUID `json:"rule_id,omitempty"`
	BeneficiaryID   *uuid.UUID `json:"beneficiary_id,omitempty"`
	SavingsWalletID *uuid.UUID `json:"savings_wallet_id,omitempty"`
	DestinationType string     `json:"destination_type"`
	AmountKobo      int64      `json:"amount_kobo"`
	Status          string     `json:"status"`
	ErrorMessage    string     `json:"error_message,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}
