package kyc

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// WebhookTolerance is how far a signed timestamp may be from now (Bytid: reject older than five minutes).
const WebhookTolerance = 5 * time.Minute

var (
	ErrWebhookNotConfigured = errors.New("bytid webhook secret not configured")
	ErrInvalidSignature     = errors.New("invalid webhook signature")
	ErrStaleSignature       = errors.New("webhook timestamp outside tolerance")
)

// VerifyBytidSignature checks the "Bytid-Signature" header.
//
// Documented format: "t=<unix seconds>,v1=<hex>" where v1 is HMAC-SHA256 of "<t>.<raw body>"
// keyed with the endpoint signing secret (whsec_...). The raw, unparsed body must be used.
func VerifyBytidSignature(secret string, rawBody []byte, header string, now time.Time) error {
	if strings.TrimSpace(secret) == "" {
		return ErrWebhookNotConfigured
	}
	var ts string
	var candidates []string
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts = kv[1]
		case "v1":
			candidates = append(candidates, kv[1])
		}
	}
	if ts == "" || len(candidates) == 0 {
		return ErrInvalidSignature
	}
	secs, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	age := now.Sub(time.Unix(secs, 0))
	if age > WebhookTolerance || age < -WebhookTolerance {
		return ErrStaleSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(rawBody)
	expected := []byte(hex.EncodeToString(mac.Sum(nil)))
	for _, c := range candidates {
		if hmac.Equal(expected, []byte(c)) {
			return nil
		}
	}
	return ErrInvalidSignature
}

// SignBytidPayload builds a valid header value. Used by tests and the local webhook script.
func SignBytidPayload(secret string, rawBody []byte, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(rawBody)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}
