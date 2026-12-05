package httpx

import (
	"net/mail"
	"regexp"
	"strings"
)

var phoneRe = regexp.MustCompile(`^\+?[0-9]{10,15}$`)

func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func ValidEmail(s string) bool {
	s = NormalizeEmail(s)
	if s == "" || len(s) > 254 {
		return false
	}
	_, err := mail.ParseAddress(s)
	return err == nil
}

func ValidPhone(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true // optional
	}
	return phoneRe.MatchString(s)
}

func CleanString(s string, max int) string {
	s = strings.TrimSpace(s)
	if max > 0 && len(s) > max {
		return s[:max]
	}
	return s
}

func ValidName(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) >= 2 && len(s) <= 100
}

func ValidPassword(s string) bool {
	// Minimum 8 chars; require a mix to avoid trivially weak passwords.
	if len(s) < 8 || len(s) > 128 {
		return false
	}
	var hasLetter, hasDigit bool
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasLetter = true
		}
	}
	return hasLetter && hasDigit
}
