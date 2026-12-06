package splitter

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/httpx"
)

var ErrNotFound = fmt.Errorf("split rule not found")

type Service struct {
	repo   *Repository
	engine *Engine
}

func NewService(repo *Repository, engine *Engine) *Service {
	return &Service{repo: repo, engine: engine}
}

func (s *Service) CreateRule(ctx context.Context, userID uuid.UUID, req CreateRuleRequest) (*SplitRule, error) {
	name := httpx.CleanString(req.Name, 100)
	if !httpx.ValidName(name) {
		return nil, fmt.Errorf("name must be between 2 and 100 characters")
	}
	ruleType := RuleType(strings.ToLower(strings.TrimSpace(req.RuleType)))
	destType := DestinationType(strings.ToLower(strings.TrimSpace(req.DestinationType)))
	if ruleType != RulePercentage && ruleType != RuleFixed && ruleType != RuleSavings {
		return nil, fmt.Errorf("rule_type must be percentage, fixed, or savings")
	}
	if destType != DestBeneficiary && destType != DestSavingsWallet && destType != DestInternal {
		return nil, fmt.Errorf("destination_type must be beneficiary, savings_wallet, or internal")
	}
	freq := Frequency(strings.ToLower(strings.TrimSpace(req.PayCycleFrequency)))
	if freq == "" {
		freq = FreqMonthly
	}
	if freq != FreqMonthly {
		return nil, fmt.Errorf("pay_cycle_frequency must be monthly in v1")
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "NGN"
	}
	if currency != "NGN" {
		return nil, fmt.Errorf("only NGN currency is supported")
	}
	priority := req.Priority
	if priority <= 0 {
		priority = 100
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}

	rule := &SplitRule{
		UserID: userID, Name: name, RuleType: ruleType, DestinationType: destType,
		Priority: priority, IsActive: active, PayCycleFrequency: freq, MinimumBalanceKobo: req.MinimumBalanceKobo, Currency: currency,
	}
	if req.MinimumBalanceKobo < 0 {
		return nil, fmt.Errorf("minimum_balance_kobo cannot be negative")
	}

	if req.BeneficiaryID != "" {
		id, err := uuid.Parse(req.BeneficiaryID)
		if err != nil {
			return nil, fmt.Errorf("invalid beneficiary_id")
		}
		rule.BeneficiaryID = &id
	}
	if req.SavingsWalletID != "" {
		id, err := uuid.Parse(req.SavingsWalletID)
		if err != nil {
			return nil, fmt.Errorf("invalid savings_wallet_id")
		}
		rule.SavingsWalletID = &id
	}

	switch ruleType {
	case RulePercentage:
		if req.Percent <= 0 || req.Percent > 100 {
			return nil, fmt.Errorf("percent must be > 0 and <= 100")
		}
		bps := int(req.Percent*100 + 0.5)
		if bps <= 0 || bps > 10000 {
			return nil, fmt.Errorf("percent is out of range")
		}
		rule.PercentBPS = &bps
		rule.FixedAmountKobo = nil
	case RuleFixed, RuleSavings:
		if req.FixedAmountKobo <= 0 {
			return nil, fmt.Errorf("fixed_amount_kobo must be > 0 for fixed/savings rules")
		}
		rule.FixedAmountKobo = &req.FixedAmountKobo
		rule.PercentBPS = nil
	}

	// Destination validation
	switch destType {
	case DestBeneficiary:
		if rule.BeneficiaryID == nil {
			return nil, fmt.Errorf("beneficiary_id is required for beneficiary destination")
		}
		rule.SavingsWalletID = nil
	case DestSavingsWallet:
		if rule.SavingsWalletID == nil {
			return nil, fmt.Errorf("savings_wallet_id is required for savings_wallet destination")
		}
		rule.BeneficiaryID = nil
	case DestInternal:
		rule.BeneficiaryID = nil
		rule.SavingsWalletID = nil
	}

	// A destination can be assigned to at most one split rule per user.
	if rule.BeneficiaryID != nil {
		owned, err := s.repo.DestinationBelongsToUser(ctx, userID, *rule.BeneficiaryID, "beneficiary")
		if err != nil {
			return nil, err
		}
		if !owned {
			return nil, fmt.Errorf("beneficiary not found or inactive")
		}
		used, err := s.repo.DestinationHasRule(ctx, userID, "beneficiary", *rule.BeneficiaryID)
		if err != nil {
			return nil, err
		}
		if used {
			return nil, fmt.Errorf("this beneficiary already has a split rule")
		}
	}
	if rule.SavingsWalletID != nil {
		owned, err := s.repo.DestinationBelongsToUser(ctx, userID, *rule.SavingsWalletID, "savings_wallet")
		if err != nil {
			return nil, err
		}
		if !owned {
			return nil, fmt.Errorf("active savings wallet not found")
		}
		used, err := s.repo.DestinationHasRule(ctx, userID, "savings_wallet", *rule.SavingsWalletID)
		if err != nil {
			return nil, err
		}
		if used {
			return nil, fmt.Errorf("this wallet already has a split rule")
		}
	}
	if err := s.repo.CreateRule(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *Service) ListRules(ctx context.Context, userID uuid.UUID) ([]SplitRule, error) {
	return s.repo.ListRulesByUser(ctx, userID)
}

func (s *Service) UpdateRule(ctx context.Context, userID, id uuid.UUID, req UpdateRuleRequest) (*SplitRule, error) {
	if req.Name != nil {
		n := httpx.CleanString(*req.Name, 100)
		if !httpx.ValidName(n) {
			return nil, fmt.Errorf("name must be between 2 and 100 characters")
		}
		req.Name = &n
	}
	if req.PayCycleFrequency != nil {
		f := Frequency(strings.ToLower(strings.TrimSpace(*req.PayCycleFrequency)))
		if f != FreqMonthly {
			return nil, fmt.Errorf("pay_cycle_frequency must be monthly in v1")
		}
		s := string(f)
		req.PayCycleFrequency = &s
	}
	if req.MinimumBalanceKobo != nil && *req.MinimumBalanceKobo < 0 {
		return nil, fmt.Errorf("minimum_balance_kobo cannot be negative")
	}
	// For type changes, percent/fixed handled in repo; ensure not both
	if req.Percent != nil && (*req.Percent <= 0 || *req.Percent > 100) {
		return nil, fmt.Errorf("percent must be > 0 and <= 100")
	}
	if req.FixedAmountKobo != nil && *req.FixedAmountKobo <= 0 {
		return nil, fmt.Errorf("fixed_amount_kobo must be > 0")
	}
	rule, err := s.repo.UpdateRule(ctx, userID, id, req)
	if err != nil {
		return nil, err
	}
	if rule == nil {
		return nil, ErrNotFound
	}
	return rule, nil
}

func (s *Service) DeleteRule(ctx context.Context, userID, id uuid.UUID) error {
	ok, err := s.repo.DeleteRule(ctx, userID, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Preview(ctx context.Context, userID uuid.UUID, amountKobo int64) (*PreviewResponse, error) {
	if amountKobo <= 0 {
		return nil, fmt.Errorf("amount_kobo must be greater than zero")
	}
	rules, err := s.repo.ListActiveRulesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.engine.Compute(amountKobo, rules)
}
