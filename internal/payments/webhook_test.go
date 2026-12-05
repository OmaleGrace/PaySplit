package payments

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"testing"
)

func TestVerifyWebhookSignature(t *testing.T) {
	body := []byte(`{"event":"charge.success","data":{"reference":"abc"}}`)
	secret := "test_secret"
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	if !VerifyWebhookSignature(body, sig, secret) {
		t.Fatal("expected valid signature")
	}
	if VerifyWebhookSignature(body, "bad", secret) {
		t.Fatal("expected invalid signature")
	}
	if VerifyWebhookSignature(body, sig, "wrong") {
		t.Fatal("expected invalid signature for wrong secret")
	}
}
