package httpx

import (
	"net/http/httptest"
	"testing"
)

func TestClientIPUsesProxyAppendedHop(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := ClientIP(r); got != "203.0.113.9" {
		t.Fatalf("spoofed leftmost hop must be ignored, got %s", got)
	}
}

func TestClientIPFallsBackToRemoteAddr(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "198.51.100.7:4242"
	if got := ClientIP(r); got != "198.51.100.7" {
		t.Fatalf("got %s", got)
	}
}

func TestRateLimiterBlocksAfterLimit(t *testing.T) {
	rl := NewRateLimiter(3)
	for i := 0; i < 3; i++ {
		if !rl.allow("k") {
			t.Fatalf("request %d should pass", i)
		}
	}
	if rl.allow("k") {
		t.Fatal("4th request must be blocked")
	}
	if !rl.allow("other") {
		t.Fatal("other key unaffected")
	}
}
