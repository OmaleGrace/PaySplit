package admin

import "testing"

func TestPayinEligibility(t *testing.T) {
	cases := []struct {
		name     string
		kyc      bool
		salary   string
		wantOK   bool
		wantText string
	}{
		{"verified with active account", true, "active", true, ""},
		{"unverified", false, "active", false, "KYC"},
		{"no salary account", true, "", false, "no provisioned"},
		{"pending account", true, "pending", false, "not active"},
		{"suspended account", true, "suspended", false, "not active"},
	}
	for _, c := range cases {
		ok, reason := PayinEligibility(c.kyc, c.salary)
		if ok != c.wantOK {
			t.Fatalf("%s: ok=%v want %v (%s)", c.name, ok, c.wantOK, reason)
		}
		if !ok && !contains(reason, c.wantText) {
			t.Fatalf("%s: reason %q missing %q", c.name, reason, c.wantText)
		}
	}
}

func TestValidatePayinAmount(t *testing.T) {
	for _, bad := range []int64{-1, 0, MinAdminPayinKobo - 1, MaxAdminPayinKobo + 1} {
		if ValidatePayinAmount(bad) == nil {
			t.Fatalf("expected %d to be rejected", bad)
		}
	}
	for _, good := range []int64{MinAdminPayinKobo, 600_000_00, MaxAdminPayinKobo} {
		if err := ValidatePayinAmount(good); err != nil {
			t.Fatalf("expected %d accepted: %v", good, err)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
