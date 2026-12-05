package wallet

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/ledger"
)

var (
	ErrNotFound    = errors.New("wallet not found")
	ErrInvalidType = errors.New("invalid wallet type")
)

type Service struct {
	repo   *Repository
	ledger *ledger.Service
}

func NewService(repo *Repository, ledgerSvc *ledger.Service) *Service {
	return &Service{repo: repo, ledger: ledgerSvc}
}

func (s *Service) Create(ctx context.Context, userID uuid.UUID, req CreateWalletRequest) (*Wallet, error) {
	name := httpx.CleanString(req.Name, 100)
	if name == "" {
		return nil, fmt.Errorf("wallet name is required")
	}
	wtype := req.Type
	if wtype == "" {
		wtype = TypeSavings
	}
	if wtype != TypeMain && wtype != TypeSavings {
		return nil, ErrInvalidType
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "NGN"
	}
	if currency != "NGN" {
		return nil, fmt.Errorf("only NGN is supported at this time")
	}

	acctName := "wallet:" + name
	acct, err := s.ledger.GetOrCreateUserAccount(ctx, userID, acctName, ledger.AccountLiability, currency)
	if err != nil {
		return nil, err
	}
	w := &Wallet{
		UserID:          userID,
		Name:            name,
		Type:            wtype,
		Currency:        currency,
		Status:          StatusActive,
		LedgerAccountID: acct.ID,
	}
	if err := s.repo.Create(ctx, w); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil, fmt.Errorf("wallet with this name already exists")
		}
		return nil, err
	}
	w.BalanceKobo, _ = s.ledger.GetAccountBalance(ctx, w.LedgerAccountID)
	return w, nil
}

func (s *Service) EnsureDefaultWallets(ctx context.Context, userID uuid.UUID) error {
	existing, err := s.repo.ListByUser(ctx, userID)
	if err != nil {
		return err
	}
	hasMain := false
	hasSavings := false
	for _, w := range existing {
		if w.Type == TypeMain {
			hasMain = true
		}
		if w.Type == TypeSavings {
			hasSavings = true
		}
	}
	if !hasMain {
		if _, err := s.createSystemNamed(ctx, userID, "Main Wallet", TypeMain); err != nil {
			return err
		}
	}
	if !hasSavings {
		if _, err := s.createSystemNamed(ctx, userID, "Savings Wallet", TypeSavings); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) createSystemNamed(ctx context.Context, userID uuid.UUID, name string, t WalletType) (*Wallet, error) {
	acct, err := s.ledger.GetOrCreateUserAccount(ctx, userID, "wallet:"+strings.ToLower(strings.ReplaceAll(name, " ", "_")), ledger.AccountLiability, "NGN")
	if err != nil {
		return nil, err
	}
	w := &Wallet{UserID: userID, Name: name, Type: t, Currency: "NGN", Status: StatusActive, LedgerAccountID: acct.ID}
	if err := s.repo.Create(ctx, w); err != nil {
		// ignore duplicate on race
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return s.repo.GetMainByUser(ctx, userID)
		}
		return nil, err
	}
	return w, nil
}

func (s *Service) Get(ctx context.Context, userID, walletID uuid.UUID) (*Wallet, error) {
	w, err := s.repo.GetByID(ctx, userID, walletID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, ErrNotFound
	}
	bal, err := s.ledger.GetAccountBalance(ctx, w.LedgerAccountID)
	if err != nil {
		return nil, err
	}
	w.BalanceKobo = bal
	return w, nil
}

func (s *Service) List(ctx context.Context, userID uuid.UUID) ([]Wallet, error) {
	wallets, err := s.repo.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range wallets {
		bal, err := s.ledger.GetAccountBalance(ctx, wallets[i].LedgerAccountID)
		if err != nil {
			return nil, err
		}
		wallets[i].BalanceKobo = bal
	}
	return wallets, nil
}

func (s *Service) GetMain(ctx context.Context, userID uuid.UUID) (*Wallet, error) {
	w, err := s.repo.GetMainByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		if err := s.EnsureDefaultWallets(ctx, userID); err != nil {
			return nil, err
		}
		w, err = s.repo.GetMainByUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		if w == nil {
			return nil, ErrNotFound
		}
	}
	bal, err := s.ledger.GetAccountBalance(ctx, w.LedgerAccountID)
	if err != nil {
		return nil, err
	}
	w.BalanceKobo = bal
	return w, nil
}
