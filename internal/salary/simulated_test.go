package salary

import (
	"regexp"
	"testing"

	"github.com/google/uuid"
)

func TestDVANotAvailableOnlyMatchesTheFeatureRefusal(t *testing.T) {
	if !DVANotAvailable("paystack: Dedicated NUBAN is not available for your business") {
		t.Fatal("must match the provider's feature refusal")
	}
	for _, other := range []string{"paystack: Customer not found", "timeout", "paystack: Invalid key", ""} {
		if DVANotAvailable(other) {
			t.Fatalf("%q must NOT trigger the fallback", other)
		}
	}
}

func TestSimulatedAccountNumberShapeAndStability(t *testing.T) {
	id := uuid.New()
	a, b := SimulatedAccountNumber(id), SimulatedAccountNumber(id)
	if a != b {
		t.Fatal("must be deterministic per user")
	}
	if !regexp.MustCompile(`^99\d{8}$`).MatchString(a) {
		t.Fatalf("bad shape %q", a)
	}
	if SimulatedAccountNumber(uuid.New()) == a {
		t.Fatal("different users should (almost surely) differ")
	}
}
