package kyc

import (
	"errors"
	"testing"
	"time"
)

// The expected value below was computed independently (Python hmac/hashlib) from the documented
// scheme: HMAC-SHA256 over "<t>.<raw body>" keyed with the signing secret, hex encoded.
const (
	vecSecret = "whsec_testsecret"
	vecBody   = `{"id":"evt_1","type":"kyc.completed"}`
	vecT      = int64(1790590000)
	vecSig    = "f84c4eccf31cf21a42ebd10e658796898ef58da2272d24c02f41cc6709533134"
)

func vecHeader() string { return "t=1790590000,v1=" + vecSig }

func TestSignatureKnownVector(t *testing.T) {
	now := time.Unix(vecT+10, 0)
	if err := VerifyBytidSignature(vecSecret, []byte(vecBody), vecHeader(), now); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if got := SignBytidPayload(vecSecret, []byte(vecBody), time.Unix(vecT, 0)); got != vecHeader() {
		t.Fatalf("SignBytidPayload = %q, want %q", got, vecHeader())
	}
}

func TestSignatureRejections(t *testing.T) {
	now := time.Unix(vecT+10, 0)
	cases := []struct {
		name   string
		secret string
		body   string
		header string
		now    time.Time
		want   error
	}{
		{"wrong secret", "whsec_other", vecBody, vecHeader(), now, ErrInvalidSignature},
		{"tampered body", vecSecret, vecBody + " ", vecHeader(), now, ErrInvalidSignature},
		{"tampered signature", vecSecret, vecBody, "t=1790590000,v1=" + vecSig[:len(vecSig)-1] + "0", now, ErrInvalidSignature},
		{"empty header", vecSecret, vecBody, "", now, ErrInvalidSignature},
		{"missing v1", vecSecret, vecBody, "t=1790590000", now, ErrInvalidSignature},
		{"missing t", vecSecret, vecBody, "v1=" + vecSig, now, ErrInvalidSignature},
		{"garbage t", vecSecret, vecBody, "t=abc,v1=" + vecSig, now, ErrInvalidSignature},
		{"timestamp swapped", vecSecret, vecBody, "t=1790590001,v1=" + vecSig, now, ErrInvalidSignature},
		{"replay older than 5 minutes", vecSecret, vecBody, vecHeader(), time.Unix(vecT+301, 0), ErrStaleSignature},
		{"timestamp too far in future", vecSecret, vecBody, vecHeader(), time.Unix(vecT-301, 0), ErrStaleSignature},
		{"no secret configured", "", vecBody, vecHeader(), now, ErrWebhookNotConfigured},
	}
	for _, c := range cases {
		err := VerifyBytidSignature(c.secret, []byte(c.body), c.header, c.now)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
}

func TestSignatureEdgeOfTolerance(t *testing.T) {
	if err := VerifyBytidSignature(vecSecret, []byte(vecBody), vecHeader(), time.Unix(vecT+300, 0)); err != nil {
		t.Fatalf("exactly 5 minutes old should still pass: %v", err)
	}
}

func TestSignatureAcceptsAnyMatchingV1(t *testing.T) {
	header := "t=1790590000,v1=deadbeef,v1=" + vecSig
	if err := VerifyBytidSignature(vecSecret, []byte(vecBody), header, time.Unix(vecT, 0)); err != nil {
		t.Fatalf("a matching v1 among several should pass: %v", err)
	}
}
