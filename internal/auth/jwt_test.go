package auth

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestJWTManagerAccessAndRefresh(t *testing.T) {
	m := NewJWTManager("0123456789abcdef0123456789abcdef", 15*time.Minute, 24*time.Hour, "paysplit")
	uid := uuid.New()
	access, _, err := m.GenerateAccessToken(uid, "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := m.Parse(access)
	if err != nil {
		t.Fatal(err)
	}
	if claims.UserID != uid.String() || claims.Email != "user@example.com" || claims.TokenType != TokenTypeAccess {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	refresh, _, _, err := m.GenerateRefreshToken(uid, "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rclaims, err := m.Parse(refresh)
	if err != nil {
		t.Fatal(err)
	}
	if rclaims.TokenType != TokenTypeRefresh {
		t.Fatalf("expected refresh token type")
	}
}

func TestJWTManagerRejectsTampered(t *testing.T) {
	m := NewJWTManager("0123456789abcdef0123456789abcdef", 15*time.Minute, 24*time.Hour, "paysplit")
	uid := uuid.New()
	access, _, err := m.GenerateAccessToken(uid, "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	// tamper
	bad := access + "x"
	if _, err := m.Parse(bad); err == nil {
		t.Fatal("expected parse error")
	}
}
