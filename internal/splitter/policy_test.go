package splitter

import (
	"errors"
	"testing"

	"github.com/recoding/paysplit/internal/payments"
)

func TestDefinitiveTransferRejectionClassification(t *testing.T) {
	for _, status := range []int{400, 401, 403, 422} {
		err := &payments.APIError{StatusCode: status, Message: "rejected"}
		if !isDefinitiveTransferRejection(err) {
			t.Errorf("HTTP %d should be definitive", status)
		}
	}
	for _, status := range []int{408, 409, 429, 500, 502, 503} {
		err := &payments.APIError{StatusCode: status, Message: "uncertain"}
		if isDefinitiveTransferRejection(err) {
			t.Errorf("HTTP %d must remain ambiguous", status)
		}
	}
	if isDefinitiveTransferRejection(errors.New("network timeout")) {
		t.Fatal("network errors must remain ambiguous")
	}
}

func TestRequestedRuleAmountKobo(t *testing.T) {
	bps := 1000
	fixed := int64(12500)
	if got := requestedRuleAmountKobo(60000000, SplitRule{RuleType: RulePercentage, PercentBPS: &bps}); got != 6000000 {
		t.Fatalf("percentage amount = %d, want 6000000", got)
	}
	if got := requestedRuleAmountKobo(60000000, SplitRule{RuleType: RuleFixed, FixedAmountKobo: &fixed}); got != fixed {
		t.Fatalf("fixed amount = %d, want %d", got, fixed)
	}
}
