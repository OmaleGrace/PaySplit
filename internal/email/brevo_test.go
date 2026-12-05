package email

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBrevoSenderSendSuccess(t *testing.T) {
	var gotAPIKey string
	var gotContentType string
	var gotPayload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("api-key")
		gotContentType = r.Header.Get("Content-Type")
		if r.Method != http.MethodPost {
			t.Fatalf("method=%s", r.Method)
		}
		if r.URL.Path != "/v3/smtp/email" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"messageId":"<msg-123@brevo>"}`))
	}))
	defer srv.Close()

	s := BrevoSender{
		APIKey:  "brevo-test-key",
		BaseURL: srv.URL,
		From:    "PaySplit <no-reply@paysplit.local>",
		Client:  srv.Client(),
	}
	id, err := s.Send(context.Background(), "user@example.com", "Welcome to PaySplit", "hello", "<p>hello</p>")
	if err != nil {
		t.Fatalf("Send returned error: %v", err)
	}
	if id != "<msg-123@brevo>" {
		t.Fatalf("message id=%q", id)
	}
	if gotAPIKey != "brevo-test-key" {
		t.Fatalf("api-key header=%q", gotAPIKey)
	}
	if gotContentType != "application/json" {
		t.Fatalf("content-type=%q", gotContentType)
	}
	if gotPayload["subject"] != "Welcome to PaySplit" {
		t.Fatalf("subject=%v", gotPayload["subject"])
	}
	sender, _ := gotPayload["sender"].(map[string]any)
	if sender["email"] != "no-reply@paysplit.local" {
		t.Fatalf("sender email=%v", sender["email"])
	}
	to, _ := gotPayload["to"].([]any)
	if len(to) != 1 {
		t.Fatalf("to len=%d", len(to))
	}
}

func TestBrevoSenderSendError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"Invalid API key"}`))
	}))
	defer srv.Close()

	s := BrevoSender{APIKey: "bad", BaseURL: srv.URL, From: "PaySplit <no-reply@paysplit.local>", Client: srv.Client()}
	_, err := s.Send(context.Background(), "user@example.com", "Subject", "text", "")
	if err == nil {
		t.Fatal("expected error")
	}
	if err.Error() != "brevo: Invalid API key" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBrevoSenderRequiresConfig(t *testing.T) {
	_, err := (BrevoSender{BaseURL: "https://api.brevo.com", From: "PaySplit <no-reply@paysplit.local>"}).Send(context.Background(), "user@example.com", "s", "t", "")
	if err == nil {
		t.Fatal("expected config error")
	}
}
