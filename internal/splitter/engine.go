package splitter

import (
	"fmt"
	"sort"

	"github.com/recoding/paysplit/internal/money"
)

type Engine struct{}

func NewEngine() *Engine { return &Engine{} }

func (e *Engine) Compute(totalKobo int64, rules []SplitRule) (*PreviewResponse, error) {
	if totalKobo <= 0 {
		return nil, fmt.Errorf("amount must be greater than zero")
	}
	// Copy and sort by priority asc, then created_at asc (already in query but keep deterministic).
	sorted := make([]SplitRule, 0, len(rules))
	for _, r := range rules {
		if r.IsActive {
			sorted = append(sorted, r)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
	})

	resp := &PreviewResponse{
		TotalAmountKobo: totalKobo,
		Currency:        "NGN",
		Allocations:     []Allocation{},
	}
	remaining := totalKobo

	for _, r := range sorted {
		if r.MinimumBalanceKobo > 0 && totalKobo < r.MinimumBalanceKobo {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("rule '%s' skipped: minimum balance not met", r.Name))
			continue
		}
		var amount int64
		switch r.RuleType {
		case RulePercentage:
			if r.PercentBPS == nil || *r.PercentBPS <= 0 {
				return nil, fmt.Errorf("rule '%s' has invalid percentage", r.Name)
			}
			amount = int64(money.MulPercent(money.Kobo(totalKobo), int64(*r.PercentBPS)))
		case RuleFixed, RuleSavings:
			if r.FixedAmountKobo == nil || *r.FixedAmountKobo <= 0 {
				return nil, fmt.Errorf("rule '%s' has invalid fixed amount", r.Name)
			}
			amount = *r.FixedAmountKobo
		default:
			return nil, fmt.Errorf("rule '%s' has unsupported type", r.Name)
		}

		if amount <= 0 {
			continue
		}
		if amount > remaining {
			// Do not over-allocate. Skip and warn (priority-based).
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("rule '%s' skipped: insufficient remaining balance", r.Name))
			continue
		}
		remaining -= amount
		resp.AllocatedAmountKobo += amount
		resp.Allocations = append(resp.Allocations, Allocation{
			RuleID:          r.ID,
			RuleName:        r.Name,
			RuleType:        r.RuleType,
			DestinationType: r.DestinationType,
			BeneficiaryID:   r.BeneficiaryID,
			SavingsWalletID: r.SavingsWalletID,
			AmountKobo:      amount,
			Priority:        r.Priority,
		})
	}

	resp.RemainderAmountKobo = remaining
	if resp.AllocatedAmountKobo+resp.RemainderAmountKobo != totalKobo {
		return nil, fmt.Errorf("allocation invariant violated")
	}
	if resp.AllocatedAmountKobo > totalKobo {
		return nil, fmt.Errorf("allocations exceed total amount")
	}
	return resp, nil
}
