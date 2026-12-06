package splitter

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func ptrInt(v int) *int     { return &v }
func ptrI64(v int64) *int64 { return &v }

func TestCompute_PercentageFixedSavings(t *testing.T) {
	eng := NewEngine()
	ben1 := uuid.New()
	ben2 := uuid.New()
	sav := uuid.New()
	rules := []SplitRule{
		{ID: uuid.New(), Name: "Save 10%", RuleType: RulePercentage, DestinationType: DestSavingsWallet, SavingsWalletID: &sav, PercentBPS: ptrInt(1000), Priority: 1, IsActive: true, CreatedAt: time.Now()},
		{ID: uuid.New(), Name: "Mother", RuleType: RuleFixed, DestinationType: DestBeneficiary, BeneficiaryID: &ben1, FixedAmountKobo: ptrI64(10000000), Priority: 2, IsActive: true, CreatedAt: time.Now()},
		{ID: uuid.New(), Name: "Brother", RuleType: RuleFixed, DestinationType: DestBeneficiary, BeneficiaryID: &ben2, FixedAmountKobo: ptrI64(5000000), Priority: 3, IsActive: true, CreatedAt: time.Now()},
		{ID: uuid.New(), Name: "Extra savings", RuleType: RuleSavings, DestinationType: DestSavingsWallet, SavingsWalletID: &sav, FixedAmountKobo: ptrI64(20000000), Priority: 4, IsActive: true, CreatedAt: time.Now()},
	}
	resp, err := eng.Compute(60000000, rules) // 600,000 NGN
	if err != nil {
		t.Fatalf("compute error: %v", err)
	}
	if resp.AllocatedAmountKobo != 41000000 {
		t.Fatalf("allocated = %d, want 41000000", resp.AllocatedAmountKobo)
	}
	if resp.RemainderAmountKobo != 19000000 {
		t.Fatalf("remainder = %d, want 19000000", resp.RemainderAmountKobo)
	}
	if len(resp.Allocations) != 4 {
		t.Fatalf("allocations = %d, want 4", len(resp.Allocations))
	}
}

func TestCompute_RoundingHalfUp(t *testing.T) {
	eng := NewEngine()
	rules := []SplitRule{{ID: uuid.New(), Name: "10%", RuleType: RulePercentage, DestinationType: DestInternal, PercentBPS: ptrInt(1000), Priority: 1, IsActive: true}}
	// 1001 kobo * 10% = 100.1 -> rounds to 100
	resp, err := eng.Compute(1001, rules)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Allocations[0].AmountKobo != 100 {
		t.Fatalf("got %d want 100", resp.Allocations[0].AmountKobo)
	}
	// 1005 * 10% = 100.5 -> rounds to 101
	resp, err = eng.Compute(1005, rules)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Allocations[0].AmountKobo != 101 {
		t.Fatalf("got %d want 101", resp.Allocations[0].AmountKobo)
	}
}

func TestCompute_DoesNotExceedTotal(t *testing.T) {
	eng := NewEngine()
	rules := []SplitRule{
		{ID: uuid.New(), Name: "A", RuleType: RuleFixed, DestinationType: DestInternal, FixedAmountKobo: ptrI64(700), Priority: 1, IsActive: true},
		{ID: uuid.New(), Name: "B", RuleType: RuleFixed, DestinationType: DestInternal, FixedAmountKobo: ptrI64(700), Priority: 2, IsActive: true},
	}
	resp, err := eng.Compute(1000, rules)
	if err != nil {
		t.Fatal(err)
	}
	if resp.AllocatedAmountKobo != 700 {
		t.Fatalf("allocated %d", resp.AllocatedAmountKobo)
	}
	if resp.RemainderAmountKobo != 300 {
		t.Fatalf("remainder %d", resp.RemainderAmountKobo)
	}
	if len(resp.Warnings) == 0 {
		t.Fatalf("expected warning")
	}
}

func TestCompute_Invariant(t *testing.T) {
	eng := NewEngine()
	rules := []SplitRule{
		{ID: uuid.New(), Name: "33.33%", RuleType: RulePercentage, DestinationType: DestInternal, PercentBPS: ptrInt(3333), Priority: 1, IsActive: true},
		{ID: uuid.New(), Name: "33.33%", RuleType: RulePercentage, DestinationType: DestInternal, PercentBPS: ptrInt(3333), Priority: 2, IsActive: true},
		{ID: uuid.New(), Name: "33.34%", RuleType: RulePercentage, DestinationType: DestInternal, PercentBPS: ptrInt(3334), Priority: 3, IsActive: true},
	}
	resp, err := eng.Compute(10000, rules)
	if err != nil {
		t.Fatal(err)
	}
	if resp.AllocatedAmountKobo+resp.RemainderAmountKobo != resp.TotalAmountKobo {
		t.Fatalf("invariant broken: %+v", resp)
	}
}

func TestComputeWithAvailable_UsesOriginalSalaryForPercentAndSkipsUnaffordableFixed(t *testing.T) {
	eng := NewEngine()
	percentage := ptrInt(2000) // 20% of original 10,000 = 2,000
	rules := []SplitRule{
		{ID: uuid.New(), Name: "Fixed first", RuleType: RuleFixed, DestinationType: DestInternal, FixedAmountKobo: ptrI64(7000), Priority: 1, IsActive: true},
		{ID: uuid.New(), Name: "Percent second", RuleType: RulePercentage, DestinationType: DestInternal, PercentBPS: percentage, Priority: 2, IsActive: true},
	}
	got, err := eng.ComputeWithAvailable(10000, 2500, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Allocations) != 1 || got.Allocations[0].RuleName != "Percent second" || got.Allocations[0].AmountKobo != 2000 {
		t.Fatalf("unexpected allocations: %+v", got.Allocations)
	}
	if got.AllocatedAmountKobo != 2000 || got.RemainderAmountKobo != 8000 {
		t.Fatalf("unexpected totals: %+v", got)
	}
	if len(got.Warnings) != 1 {
		t.Fatalf("expected one skipped-rule warning, got %v", got.Warnings)
	}
}
