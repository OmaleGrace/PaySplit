package crypto

import "testing"

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("StrongPass123")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPassword("StrongPass123", hash); err != nil {
		t.Fatalf("expected verify success: %v", err)
	}
	if err := VerifyPassword("wrongpass", hash); err == nil {
		t.Fatalf("expected mismatch")
	}
}

func TestRandomTokenAndHash(t *testing.T) {
	tok, err := RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if tok == "" {
		t.Fatal("empty token")
	}
	h1 := HashToken(tok)
	h2 := HashToken(tok)
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("unexpected hash: %q", h1)
	}
}
