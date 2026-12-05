package money

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Kobo is the canonical integer money unit (NGN minor unit).
type Kobo int64

var ErrInvalidAmount = errors.New("invalid amount")

func ParseNGNToKobo(s string) (Kobo, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, ErrInvalidAmount
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimPrefix(s, "NGN")
	s = strings.TrimPrefix(s, "₦")
	s = strings.TrimSpace(s)
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = strings.TrimPrefix(s, "-")
	}
	if s == "" || strings.Count(s, ".") > 1 {
		return 0, ErrInvalidAmount
	}
	parts := strings.SplitN(s, ".", 2)
	whole := parts[0]
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if whole == "" {
		whole = "0"
	}
	if !isDigits(whole) || (frac != "" && !isDigits(frac)) {
		return 0, ErrInvalidAmount
	}
	if len(frac) > 2 {
		// round half up to 2dp
		// keep 3rd digit for rounding decision
		third := frac[2]
		frac = frac[:2]
		if third >= '5' {
			// add 0.01
			n, err := parseKoboParts(whole, frac)
			if err != nil {
				return 0, err
			}
			n++
			if neg {
				n = -n
			}
			return n, nil
		}
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if len(frac) > 2 {
		frac = frac[:2]
	}
	n, err := parseKoboParts(whole, frac)
	if err != nil {
		return 0, err
	}
	if neg {
		n = -n
	}
	return n, nil
}

func parseKoboParts(whole, frac string) (Kobo, error) {
	combined := whole + frac
	// strip leading zeros but keep single zero
	combined = strings.TrimLeft(combined, "0")
	if combined == "" {
		return 0, nil
	}
	bi, ok := new(big.Int).SetString(combined, 10)
	if !ok {
		return 0, ErrInvalidAmount
	}
	if !bi.IsInt64() {
		return 0, fmt.Errorf("amount out of range")
	}
	return Kobo(bi.Int64()), nil
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (k Kobo) String() string {
	sign := ""
	v := int64(k)
	if v < 0 {
		sign = "-"
		v = -v
	}
	whole := v / 100
	frac := v % 100
	return fmt.Sprintf("%s%d.%02d", sign, whole, frac)
}

func (k Kobo) Int64() int64 { return int64(k) }

func Add(a, b Kobo) Kobo { return a + b }
func Sub(a, b Kobo) Kobo { return a - b }
func MulPercent(amount Kobo, percentBps int64) Kobo {
	// percentBps: basis points where 10000 = 100%. Allows precise percentages (e.g. 10% = 1000 bps).
	// Round half up.
	n := new(big.Int).Mul(big.NewInt(int64(amount)), big.NewInt(percentBps))
	den := big.NewInt(10000)
	// half-up rounding: (n + sign(n)*den/2) / den
	half := new(big.Int).Div(den, big.NewInt(2))
	if n.Sign() >= 0 {
		n.Add(n, half)
	} else {
		n.Sub(n, half)
	}
	n.Div(n, den)
	return Kobo(n.Int64())
}

// PercentToBPS converts a percentage like 10.5 to basis points (1050).
func PercentToBPS(percent float64) (int64, error) {
	if percent < 0 || percent > 100 {
		return 0, fmt.Errorf("percentage must be between 0 and 100")
	}
	// Use integer math: round to nearest basis point.
	bps := int64(percent*100 + 0.5)
	if bps < 0 || bps > 10000 {
		return 0, fmt.Errorf("percentage out of range")
	}
	return bps, nil
}

func FormatNGN(k Kobo) string {
	return "NGN " + k.String()
}
