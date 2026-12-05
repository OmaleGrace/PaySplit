package money

import "testing"

func TestParseNGNToKobo(t *testing.T) {
	cases := []struct {
		in   string
		want Kobo
		ok   bool
	}{
		{"100", 10000, true},
		{"100.00", 10000, true},
		{"100.50", 10050, true},
		{"₦1,234.56", 123456, true},
		{"NGN 99.99", 9999, true},
		{"0", 0, true},
		{"-1.00", -100, true},
		{"bad", 0, false},
		{"1.2.3", 0, false},
	}
	for _, c := range cases {
		got, err := ParseNGNToKobo(c.in)
		if c.ok && err != nil {
			t.Fatalf("ParseNGNToKobo(%q) unexpected error: %v", c.in, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("ParseNGNToKobo(%q) expected error", c.in)
		}
		if c.ok && got != c.want {
			t.Fatalf("ParseNGNToKobo(%q)=%d want %d", c.in, got, c.want)
		}
	}
}

func TestMulPercentRounding(t *testing.T) {
	if got := MulPercent(1001, 1000); got != 100 {
		t.Fatalf("got %d want 100", got)
	}
	if got := MulPercent(1005, 1000); got != 101 {
		t.Fatalf("got %d want 101", got)
	}
	if got := MulPercent(60000000, 1000); got != 6000000 {
		t.Fatalf("got %d want 6000000", got)
	}
}

func TestFormatNGN(t *testing.T) {
	if got := FormatNGN(123456); got != "NGN 1234.56" {
		t.Fatalf("got %q", got)
	}
}
