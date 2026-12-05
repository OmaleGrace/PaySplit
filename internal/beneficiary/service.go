package beneficiary

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/payments"
)

var ErrNotFound = errors.New("beneficiary not found")

type Service struct {
	repo     *Repository
	paystack *payments.PaystackClient
}

func NewService(repo *Repository, paystack *payments.PaystackClient) *Service {
	return &Service{repo: repo, paystack: paystack}
}

func (s *Service) ListBanks(ctx context.Context) ([]payments.Bank, error) {
	if s.paystack == nil || s.paystack.SecretKey == "" {
		return nil, fmt.Errorf("paystack is not configured")
	}
	banks, err := s.paystack.ListBanks(ctx)
	if err != nil {
		return nil, err
	}
	// filter active NGN
	out := make([]payments.Bank, 0, len(banks))
	for _, b := range banks {
		if b.Active {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Service) ResolveAccount(ctx context.Context, bankCode, accountNumber string) (*payments.ResolveAccountResponse, error) {
	bankCode = strings.TrimSpace(bankCode)
	accountNumber = strings.TrimSpace(accountNumber)
	if bankCode == "" || !isDigits(accountNumber) || len(accountNumber) != 10 {
		return nil, fmt.Errorf("bank_code and a valid 10-digit account_number are required")
	}
	if s.paystack == nil || s.paystack.SecretKey == "" {
		return nil, fmt.Errorf("paystack is not configured")
	}
	return s.paystack.ResolveAccount(ctx, accountNumber, bankCode)
}

func (s *Service) Create(ctx context.Context, userID uuid.UUID, req CreateRequest) (*Beneficiary, error) {
	name := httpx.CleanString(req.Name, 100)
	if !httpx.ValidName(name) {
		return nil, fmt.Errorf("name must be between 2 and 100 characters")
	}
	bankCode := strings.TrimSpace(req.BankCode)
	accountNumber := strings.TrimSpace(req.AccountNumber)
	bankName := httpx.CleanString(req.BankName, 100)
	accountName := httpx.CleanString(req.AccountName, 150)
	relationship := httpx.CleanString(req.Relationship, 100)

	if bankCode == "" || bankName == "" {
		return nil, fmt.Errorf("bank_code and bank_name are required")
	}
	if !isDigits(accountNumber) || len(accountNumber) != 10 {
		return nil, fmt.Errorf("account_number must be a 10-digit number")
	}

	// Resolve account name via Paystack when configured.
	if s.paystack != nil && s.paystack.SecretKey != "" {
		resolved, err := s.paystack.ResolveAccount(ctx, accountNumber, bankCode)
		if err != nil {
			return nil, fmt.Errorf("bank account verification failed: %w", err)
		}
		if accountName == "" {
			accountName = httpx.CleanString(resolved.AccountName, 150)
		}
	}
	if accountName == "" {
		return nil, fmt.Errorf("account_name is required (or configure Paystack to resolve it)")
	}

	b := &Beneficiary{
		UserID:        userID,
		Name:          name,
		Relationship:  relationship,
		BankName:      bankName,
		BankCode:      bankCode,
		AccountNumber: accountNumber,
		AccountName:   accountName,
		IsActive:      true,
	}
	if err := s.repo.Create(ctx, b); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil, fmt.Errorf("beneficiary with this bank account already exists")
		}
		return nil, err
	}

	// Best-effort create transfer recipient now (also done lazily before transfer).
	if s.paystack != nil && s.paystack.SecretKey != "" {
		recip, err := s.paystack.CreateTransferRecipient(ctx, payments.CreateTransferRecipientRequest{
			Type: "nuban", Name: b.AccountName, AccountNumber: b.AccountNumber, BankCode: b.BankCode, Currency: "NGN",
		})
		if err == nil && recip.RecipientCode != "" {
			_ = s.repo.SetRecipientCode(ctx, b.ID, recip.RecipientCode)
			b.PaystackRecipientCode = recip.RecipientCode
		}
	}

	return b, nil
}

func (s *Service) List(ctx context.Context, userID uuid.UUID) ([]Beneficiary, error) {
	return s.repo.ListByUser(ctx, userID)
}

func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (*Beneficiary, error) {
	b, err := s.repo.GetByID(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrNotFound
	}
	return b, nil
}

func (s *Service) Update(ctx context.Context, userID, id uuid.UUID, req UpdateRequest) (*Beneficiary, error) {
	if req.Name != nil {
		n := httpx.CleanString(*req.Name, 100)
		if !httpx.ValidName(n) {
			return nil, fmt.Errorf("name must be between 2 and 100 characters")
		}
		req.Name = &n
	}
	if req.Relationship != nil {
		r := httpx.CleanString(*req.Relationship, 100)
		req.Relationship = &r
	}
	b, err := s.repo.Update(ctx, userID, id, req)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrNotFound
	}
	return b, nil
}

func (s *Service) Delete(ctx context.Context, userID, id uuid.UUID) error {
	ok, err := s.repo.Delete(ctx, userID, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
