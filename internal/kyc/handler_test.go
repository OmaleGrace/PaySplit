package kyc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
)

// authAs simulates auth.Middleware: it puts a user id on the request context.
func authAs(uid uuid.UUID, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), uid, "")))
	})
}

func kycRouter(h *Handler, uid *uuid.UUID) http.Handler {
	r := chi.NewRouter()
	wrap := func(f http.HandlerFunc) http.Handler {
		if uid == nil {
			return f // no authenticated user on the context
		}
		return authAs(*uid, f)
	}
	r.Method(http.MethodPost, "/verify", wrap(h.Verify))
	r.Method(http.MethodPost, "/sessions", wrap(h.StartSession))
	r.Method(http.MethodGet, "/sessions/{id}", wrap(h.GetSession))
	r.Method(http.MethodGet, "/status", wrap(h.Status))
	r.Method(http.MethodGet, "/history", wrap(h.History))
	return r
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEndpointsRequireAuthentication(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, _, _ := newTestService(t, m, Options{})
	router := kycRouter(NewHandler(svc), nil)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/verify", `{"type":"nin","id_number":"12345678901","first_name":"A","last_name":"B"}`},
		{"POST", "/sessions", ``},
		{"GET", "/sessions/" + uuid.NewString(), ``},
		{"GET", "/status", ``},
		{"GET", "/history", ``},
	} {
		if rec := do(t, router, c.method, c.path, c.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", c.method, c.path, rec.Code)
		}
	}
	if atomic32(&m.createCnt) != 0 || atomic32(&m.lookupCnt) != 0 {
		t.Fatal("unauthenticated requests must never reach the provider")
	}
}

func TestStartSessionHTTPFlow(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, pendingBody)
	svc, _, uid := newTestService(t, m, Options{})
	router := kycRouter(NewHandler(svc), &uid)

	rec := do(t, router, "POST", "/sessions", ``)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first start = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Session Session `json:"session"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Session.VerificationURL == "" || out.Session.Status != SessionPending {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	if rec2 := do(t, router, "POST", "/sessions", `{"id_types":["nin"]}`); rec2.Code != http.StatusOK {
		t.Fatalf("second start = %d, want 200 (existing session)", rec2.Code)
	}
	if rec3 := do(t, router, "POST", "/sessions", `{"id_types":["passport"]}`); rec3.Code != http.StatusBadRequest {
		t.Fatalf("unsupported id type = %d, want 400", rec3.Code)
	}
	if bad := do(t, router, "POST", "/sessions", `{"unknown":1}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", bad.Code)
	}
}

func TestSessionOwnershipOverHTTP(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, owner := newTestService(t, m, Options{})
	intruder := st.addUser("Mallory Mallory", "m@example.com")
	sess := startedSession(t, svc, owner)

	if rec := do(t, kycRouter(NewHandler(svc), &intruder), "GET", "/sessions/"+sess.ID.String(), ``); rec.Code != http.StatusNotFound {
		t.Fatalf("another user's session = %d, want 404", rec.Code)
	}
	if rec := do(t, kycRouter(NewHandler(svc), &owner), "GET", "/sessions/not-a-uuid", ``); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed id = %d, want 404", rec.Code)
	}
	rec := do(t, kycRouter(NewHandler(svc), &owner), "GET", "/sessions/"+sess.ID.String(), ``)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "verify.example") {
		t.Fatalf("owner read = %d (a finished session must not expose its link): %s", rec.Code, rec.Body.String())
	}
	if statusRec := do(t, kycRouter(NewHandler(svc), &intruder), "GET", "/status", ``); strings.Contains(statusRec.Body.String(), sess.ID.String()) {
		t.Fatal("status leaked another user's session")
	}
}

func TestProviderErrorsAreNotLeakedOverHTTP(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, errEnvelope("invalid_api_key", "key uvk_test_SECRETVALUE rejected"))
	}
	svc, _, uid := newTestService(t, m, Options{})
	rec := do(t, kycRouter(NewHandler(svc), &uid), "POST", "/sessions", ``)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "SECRETVALUE") || strings.Contains(rec.Body.String(), "invalid_api_key") {
		t.Fatalf("provider detail leaked to the client: %s", rec.Body.String())
	}
}

func TestVerifyHTTPStatusCodes(t *testing.T) {
	m := newMock(t)
	m.handler = lookupHandler(m, "verified", `{"first_name":true,"last_name":true,"date_of_birth":true}`)
	svc, _, uid := newTestService(t, m, Options{})
	router := kycRouter(NewHandler(svc), &uid)
	body := `{"type":"nin","id_number":"12345678901","first_name":"Adaeze","last_name":"Okafor","date_of_birth":"1990-01-15"}`
	if rec := do(t, router, "POST", "/verify", body); rec.Code != http.StatusOK {
		t.Fatalf("verified = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, router, "POST", "/verify", `{"type":"nin"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid input = %d, want 400", rec.Code)
	}
}

// ---- webhook endpoint ----

const hookSecret = "whsec_unit_test_secret"

func newWebhook(t *testing.T) (*WebhookHandler, *fakeStore, *bytidMock, *Session) {
	t.Helper()
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	return NewWebhookHandler(svc, hookSecret), st, m, sess
}

func signedRequest(secret, body string, at time.Time) *http.Request {
	req := httptest.NewRequest("POST", "/webhooks/bytid", strings.NewReader(body))
	req.Header.Set("Bytid-Signature", SignBytidPayload(secret, []byte(body), at))
	return req
}

func eventBody(id string, sess *Session) string {
	return `{"id":"` + id + `","type":"kyc.completed","created_at":"2026-12-05T10:00:00.000Z","environment":"test","data":{"id":"kr_1","reference":"` + sess.Reference + `","status":"completed","outcome":"verified"}}`
}

func TestWebhookRejectsBadSignatures(t *testing.T) {
	h, st, m, sess := newWebhook(t)
	body := eventBody("evt_a", sess)
	cases := map[string]*http.Request{
		"wrong secret": signedRequest("whsec_wrong", body, time.Now()),
		"stale":        signedRequest(hookSecret, body, time.Now().Add(-10*time.Minute)),
		"no header":    httptest.NewRequest("POST", "/webhooks/bytid", strings.NewReader(body)),
	}
	tampered := signedRequest(hookSecret, body, time.Now())
	tampered.Body = httpBody(strings.Replace(body, "verified", "verifieD", 1))
	cases["tampered body"] = tampered

	for name, req := range cases {
		rec := httptest.NewRecorder()
		h.HandleBytid(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, rec.Code)
		}
	}
	if st.claimCalls != 0 {
		t.Fatal("unsigned or invalid events must not be stored or processed")
	}
	if atomic32(&m.getKRCnt) != 0 {
		t.Fatal("unsigned or invalid events must not trigger provider calls")
	}
	if got := st.session(sess.ID); got.Status != SessionPending {
		t.Fatalf("session changed by an unauthenticated request: %+v", got)
	}
}

func TestWebhookRejectedWhenSecretNotConfigured(t *testing.T) {
	_, st, _, sess := newWebhook(t)
	m2 := newMock(t)
	m2.handler = hostedHandler(m2, verifiedBody)
	svc2, _, _ := newTestService(t, m2, Options{})
	h := NewWebhookHandler(svc2, "")
	rec := httptest.NewRecorder()
	h.HandleBytid(rec, signedRequest("", eventBody("evt_b", sess), time.Now()))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if st.claimCalls != 0 {
		t.Fatal("nothing may be processed without a configured secret")
	}
}

func TestWebhookValidThenDuplicate(t *testing.T) {
	h, st, m, sess := newWebhook(t)
	body := eventBody("evt_c", sess)

	rec := httptest.NewRecorder()
	h.HandleBytid(rec, signedRequest(hookSecret, body, time.Now()))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"processed"`) {
		t.Fatalf("first delivery = %d %s", rec.Code, rec.Body.String())
	}
	if got := st.session(sess.ID); got.Status != SessionVerified {
		t.Fatalf("session not verified: %+v", got)
	}

	rec = httptest.NewRecorder()
	h.HandleBytid(rec, signedRequest(hookSecret, body, time.Now()))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate"`) {
		t.Fatalf("redelivery = %d %s", rec.Code, rec.Body.String())
	}
	if atomic32(&m.getKRCnt) != 1 {
		t.Fatalf("provider fetched %d times, want 1", m.getKRCnt)
	}
}

func TestWebhookMalformedPayloads(t *testing.T) {
	h, _, _, _ := newWebhook(t)
	for name, body := range map[string]string{
		"not json":     `not json at all`,
		"missing id":   `{"type":"kyc.completed","data":{}}`,
		"missing type": `{"id":"evt_x","data":{}}`,
	} {
		rec := httptest.NewRecorder()
		h.HandleBytid(rec, signedRequest(hookSecret, body, time.Now()))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestWebhookProviderOutageReturns5xxSoBytidRetries(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 503, errEnvelope("check_unavailable", "paused"))
			return
		}
		hostedHandler(m, verifiedBody)(w, r)
	}
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	h := NewWebhookHandler(svc, hookSecret)
	rec := httptest.NewRecorder()
	h.HandleBytid(rec, signedRequest(hookSecret, eventBody("evt_d", sess), time.Now()))
	if rec.Code < 500 {
		t.Fatalf("status = %d, want 5xx", rec.Code)
	}
	if st.session(sess.ID).Status != SessionPending {
		t.Fatal("session must stay pending after a failed fetch")
	}
}
