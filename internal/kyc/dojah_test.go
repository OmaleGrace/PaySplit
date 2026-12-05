package kyc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDojahLookupNINSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/kyc/nin" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if r.Header.Get("AppId") != "app-id" {
			t.Fatalf("AppId=%q", r.Header.Get("AppId"))
		}
		if r.Header.Get("Authorization") != "secret-key" {
			t.Fatalf("Authorization=%q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("nin") != "12345678901" {
			t.Fatalf("nin=%q", r.URL.Query().Get("nin"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"entity":{"first_name":"JOHN","last_name":"DOE","date_of_birth":"1990-01-01"}}`))
	}))
	defer srv.Close()

	c := NewDojahClient("app-id", "secret-key", srv.URL)
	resp, raw, err := c.LookupNIN(context.Background(), "12345678901")
	if err != nil {
		t.Fatalf("LookupNIN error: %v", err)
	}
	if resp.Entity.FirstName != "JOHN" || resp.Entity.LastName != "DOE" {
		t.Fatalf("unexpected entity: %+v", resp.Entity)
	}
	if len(raw) == 0 {
		t.Fatal("expected raw response")
	}
}

func TestDojahLookupBVNSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// service/client may call /api/v1/kyc/bvn/full first
		if r.URL.Path != "/api/v1/kyc/bvn/full" && r.URL.Path != "/api/v1/kyc/bvn" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if r.URL.Query().Get("bvn") != "22222222222" {
			t.Fatalf("bvn=%q", r.URL.Query().Get("bvn"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"entity":{"first_name":"JANE","last_name":"DOE","date_of_birth":"1992-02-02"}}`))
	}))
	defer srv.Close()

	c := NewDojahClient("app-id", "secret-key", srv.URL)
	resp, _, err := c.LookupBVN(context.Background(), "22222222222")
	if err != nil {
		t.Fatalf("LookupBVN error: %v", err)
	}
	if resp.Entity.FirstName != "JANE" || resp.Entity.LastName != "DOE" {
		t.Fatalf("unexpected entity: %+v", resp.Entity)
	}
}

func TestDojahLookupNINProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"Invalid NIN"}`))
	}))
	defer srv.Close()

	c := NewDojahClient("app-id", "secret-key", srv.URL)
	resp, raw, err := c.LookupNIN(context.Background(), "00000000000")
	if err == nil {
		t.Fatal("expected error")
	}
	if resp != nil {
		t.Fatalf("expected nil resp, got %+v", resp)
	}
	if len(raw) == 0 {
		t.Fatal("expected raw error body")
	}
}

func TestDojahLookupBVNFallbackAndError(t *testing.T) {
	// First endpoint fails, fallback also fails -> error returned.
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not found"}`))
	}))
	defer srv.Close()

	c := NewDojahClient("app-id", "secret-key", srv.URL)
	_, _, err := c.LookupBVN(context.Background(), "22222222222")
	if err == nil {
		t.Fatal("expected error")
	}
	if calls < 2 {
		t.Fatalf("expected fallback call, calls=%d", calls)
	}
}

func TestDojahClientNotConfigured(t *testing.T) {
	c := NewDojahClient("", "", "https://api.dojah.io")
	_, _, err := c.LookupNIN(context.Background(), "12345678901")
	if err == nil {
		t.Fatal("expected config error")
	}
}
