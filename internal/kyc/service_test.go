package kyc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// ---- test harness: a fake Bytid server and a service wired to the in-memory store ----

type bytidMock struct {
	srv        *httptest.Server
	handler    func(w http.ResponseWriter, r *http.Request)
	createCnt  int32
	getKRCnt   int32
	lookupCnt  int32
	mu         sync.Mutex
	lastCreate map[string]any
}

func (m *bytidMock) created() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastCreate
}

func newMock(t *testing.T) *bytidMock {
	t.Helper()
	m := &bytidMock{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/kyc/requests":
			atomic.AddInt32(&m.createCnt, 1)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/kyc/requests/"):
			atomic.AddInt32(&m.getKRCnt, 1)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/identity/"):
			atomic.AddInt32(&m.lookupCnt, 1)
		}
		m.handler(w, r)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func newTestService(t *testing.T, m *bytidMock, opts Options) (*Service, *fakeStore, uuid.UUID) {
	t.Helper()
	st := newFakeStore()
	uid := st.addUser("Adaeze Okafor", "ada@example.com")
	return NewService(st, NewBytidClient(testKey, m.srv.URL), nil, opts), st, uid
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// hostedHandler serves a session lifecycle. `completed` is the body returned by GET /kyc/requests/{id}.
func hostedHandler(m *bytidMock, completed func(reference string) string) func(http.ResponseWriter, *http.Request) {
	var reference string
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/kyc/requests":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.mu.Lock()
			m.lastCreate = body
			m.mu.Unlock()
			reference, _ = body["reference"].(string)
			exp := time.Now().Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
			writeJSON(w, 200, okEnvelope(`{"id":"kr_1","reference":"`+reference+`","status":"pending","outcome":null,"url":"https://verify.example/kyc/kr_1#tok","expires_at":"`+exp+`"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/kyc/requests/kr_1":
			writeJSON(w, 200, completed(reference))
		default:
			writeJSON(w, 404, errEnvelope("not_found", "unknown"))
		}
	}
}

func verifiedBody(reference string) string {
	return okEnvelope(`{"id":"kr_1","reference":"` + reference + `","status":"completed","outcome":"verified","id_types":["nin","bvn"],
		"id_type":"nin","id_number":"123*****901","attempts":1,
		"verification":{"id":"v_1","status":"verified","face_match":{"status":"matched","score":91.6,"liveness":"passed"}},
		"liveness":{"id":"l_1","status":"passed","score":97,"attempts":1}}`)
}

func pendingBody(reference string) string {
	return okEnvelope(`{"id":"kr_1","reference":"` + reference + `","status":"pending","outcome":null}`)
}

func completedWith(outcome, extra string) func(string) string {
	return func(reference string) string {
		return okEnvelope(`{"id":"kr_1","reference":"` + reference + `","status":"completed","outcome":"` + outcome + `","id_types":["nin","bvn"],"id_type":"nin","id_number":"123*****901","attempts":1` + extra + `}`)
	}
}

// ---- StartSession ----

func TestStartSessionSuccessAndReuse(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, pendingBody)
	svc, st, uid := newTestService(t, m, Options{RedirectURL: "https://app.example/kyc/done"})

	sess, created, err := svc.StartSession(context.Background(), uid, StartSessionRequest{})
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if sess.VerificationURL != "https://verify.example/kyc/kr_1#tok" || sess.ProviderSessionID != "kr_1" || sess.Status != SessionPending {
		t.Fatalf("unexpected session: %+v", sess)
	}
	if !strings.HasPrefix(sess.Reference, "ps-kyc-") {
		t.Fatalf("reference = %q", sess.Reference)
	}
	if body := m.created(); body["customer_name"] != "Adaeze Okafor" || body["redirect_url"] != "https://app.example/kyc/done" {
		t.Fatalf("unexpected create body: %v", body)
	}
	if st.session(sess.ID).ProviderSessionID != "kr_1" {
		t.Fatal("provider session id not stored")
	}

	again, created, err := svc.StartSession(context.Background(), uid, StartSessionRequest{})
	if err != nil || created || again.ID != sess.ID {
		t.Fatalf("second call should return the same session: created=%v err=%v", created, err)
	}
	if atomic.LoadInt32(&m.createCnt) != 1 {
		t.Fatalf("Bytid was asked to create %d sessions, want 1", m.createCnt)
	}
}

func TestStartSessionRejectsBadIDTypes(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, pendingBody)
	svc, _, uid := newTestService(t, m, Options{})
	_, _, err := svc.StartSession(context.Background(), uid, StartSessionRequest{IDTypes: []string{"passport"}})
	var in *InputError
	if !errors.As(err, &in) {
		t.Fatalf("want InputError, got %v", err)
	}
	if atomic.LoadInt32(&m.createCnt) != 0 {
		t.Fatal("provider must not be called for invalid input")
	}
}

func TestStartSessionProviderFailureLeavesNoPendingSession(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 503, errEnvelope("check_unavailable", "paused"))
	}
	svc, st, uid := newTestService(t, m, Options{})
	_, _, err := svc.StartSession(context.Background(), uid, StartSessionRequest{})
	if !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("got %v", err)
	}
	if pending, _ := st.GetPendingSession(context.Background(), uid); pending != nil {
		t.Fatal("a failed start must not leave a pending session behind")
	}
	// the user can try again once the provider recovers
	m.handler = hostedHandler(m, pendingBody)
	if _, created, err := svc.StartSession(context.Background(), uid, StartSessionRequest{}); err != nil || !created {
		t.Fatalf("retry failed: created=%v err=%v", created, err)
	}
}

func TestStartSessionInvalidCredentials(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, errEnvelope("invalid_api_key", "bad key"))
	}
	svc, st, uid := newTestService(t, m, Options{})
	_, _, err := svc.StartSession(context.Background(), uid, StartSessionRequest{})
	if !errors.Is(err, ErrProviderCredentials) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("error leaks the key")
	}
	for _, s := range st.sessions {
		if s.Status == SessionPending || strings.Contains(s.FailureReason, "bad key") {
			t.Fatalf("session state should be failed with a generic reason: %+v", s)
		}
	}
}

func TestStartSessionNotConfigured(t *testing.T) {
	st := newFakeStore()
	uid := st.addUser("Ada Okafor", "a@example.com")
	svc := NewService(st, NewBytidClient("", "https://api.bytid.com/v1"), nil, Options{})
	if _, _, err := svc.StartSession(context.Background(), uid, StartSessionRequest{}); !errors.Is(err, ErrProviderNotConfigured) {
		t.Fatalf("got %v", err)
	}
	if len(st.sessions) != 0 {
		t.Fatal("nothing should be stored when the provider is not configured")
	}
}

// ---- GetSession / applying results ----

func startedSession(t *testing.T, svc *Service, uid uuid.UUID) *Session {
	t.Helper()
	sess, _, err := svc.StartSession(context.Background(), uid, StartSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestGetSessionVerifiedGrantsTier2(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)

	got, err := svc.GetSession(context.Background(), uid, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SessionVerified || got.TierGranted != TierFaceMatched || got.VerificationURL != "" {
		t.Fatalf("unexpected session: %+v", got)
	}
	if got.FaceMatchScore == nil || *got.FaceMatchScore != 92 {
		t.Fatalf("face match score = %v", got.FaceMatchScore)
	}
	rec := st.record(uid, "nin")
	if rec == nil || rec.Status != StatusVerified || rec.Tier != 2 || rec.Provider != "bytid" || rec.ProviderReference != "v_1" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if rec.IDNumberLast4 != "901" || rec.IDNumberMasked != "123*****901" {
		t.Fatalf("masked id not stored as given: %+v", rec)
	}
	status, _ := svc.GetStatus(context.Background(), uid)
	if status.Tier != 2 || status.KYCStatus != StatusVerified {
		t.Fatalf("status: %+v", status)
	}
	if ok, tier, _ := svc.IsVerified(context.Background(), uid); !ok || tier != 2 {
		t.Fatalf("IsVerified = %v, %d", ok, tier)
	}
}

func TestGetSessionPendingStaysPending(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, pendingBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	got, err := svc.GetSession(context.Background(), uid, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SessionPending || got.VerificationURL == "" {
		t.Fatalf("pending session should keep its link: %+v", got)
	}
	if len(st.records) != 0 {
		t.Fatal("a pending session must not create KYC records")
	}
	if ok, _, _ := svc.IsVerified(context.Background(), uid); ok {
		t.Fatal("user must not be verified while pending")
	}
}

func TestGetSessionFailureOutcomesNeverVerify(t *testing.T) {
	for _, outcome := range []string{"face_mismatch", "face_unavailable", "not_found", "liveness_failed", "document_rejected", "document_mismatch", "error"} {
		m := newMock(t)
		m.handler = hostedHandler(m, completedWith(outcome, ""))
		svc, st, uid := newTestService(t, m, Options{})
		sess := startedSession(t, svc, uid)
		got, err := svc.GetSession(context.Background(), uid, sess.ID)
		if err != nil {
			t.Fatalf("%s: %v", outcome, err)
		}
		want := SessionRejected
		if outcome == "error" {
			want = SessionFailed
		}
		if got.Status != want || got.TierGranted != 0 {
			t.Errorf("%s: status=%s tier=%d", outcome, got.Status, got.TierGranted)
		}
		if ok, tier, _ := svc.IsVerified(context.Background(), uid); ok || tier != 0 {
			t.Errorf("%s: user must not be verified", outcome)
		}
		if rec := st.record(uid, "nin"); rec != nil && rec.Status == StatusVerified {
			t.Errorf("%s: record must not be verified", outcome)
		}
	}
}

func TestVerifiedOutcomeWithInconsistentDetailIsRejected(t *testing.T) {
	cases := map[string]string{
		"face not matched": `,"verification":{"id":"v_1","status":"verified","face_match":{"status":"not_matched","score":10,"liveness":"passed"}},"liveness":{"id":"l","status":"passed"}`,
		"no face match":    `,"verification":{"id":"v_1","status":"verified","face_match":null},"liveness":{"id":"l","status":"passed"}`,
		"liveness not run": `,"verification":{"id":"v_1","status":"verified","face_match":{"status":"matched","score":90,"liveness":"not_checked"}},"liveness":{"id":"l","status":"passed"}`,
		"liveness failed":  `,"verification":{"id":"v_1","status":"verified","face_match":{"status":"matched","score":90,"liveness":"passed"}},"liveness":{"id":"l","status":"failed"}`,
		"id not verified":  `,"verification":{"id":"v_1","status":"not_found","face_match":{"status":"matched","score":90,"liveness":"passed"}},"liveness":{"id":"l","status":"passed"}`,
		"no verification":  ``,
	}
	for name, extra := range cases {
		m := newMock(t)
		m.handler = hostedHandler(m, completedWith("verified", extra))
		svc, _, uid := newTestService(t, m, Options{})
		sess := startedSession(t, svc, uid)
		got, err := svc.GetSession(context.Background(), uid, sess.ID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Status != SessionRejected || got.TierGranted != 0 {
			t.Errorf("%s: status=%s tier=%d, want rejected/0", name, got.Status, got.TierGranted)
		}
		if ok, _, _ := svc.IsVerified(context.Background(), uid); ok {
			t.Errorf("%s: must not verify", name)
		}
	}
}

func TestReferenceMismatchIsNotApplied(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, func(string) string { return verifiedBody("someone-elses-reference") })
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	got, err := svc.GetSession(context.Background(), uid, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SessionPending || len(st.records) != 0 {
		t.Fatalf("a result for a different reference must be ignored: %+v", got)
	}
}

func TestStrongerVerificationIsNeverDowngraded(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, completedWith("face_mismatch", ""))
	svc, st, uid := newTestService(t, m, Options{})
	st.records[recKey(uid, "nin")] = &Record{ID: uuid.New(), UserID: uid, Provider: "dojah", VerificationType: "nin", Status: StatusVerified, Tier: 1}
	sess := startedSession(t, svc, uid)
	if _, err := svc.GetSession(context.Background(), uid, sess.ID); err != nil {
		t.Fatal(err)
	}
	if rec := st.record(uid, "nin"); rec.Status != StatusVerified || rec.Tier != 1 || rec.Provider != "dojah" {
		t.Fatalf("a failed attempt overwrote an existing verification: %+v", rec)
	}
}

func TestSessionOwnership(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, uid := newTestService(t, m, Options{})
	other := st.addUser("Other Person", "o@example.com")
	sess := startedSession(t, svc, uid)
	if _, err := svc.GetSession(context.Background(), other, sess.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("another user must get not-found, got %v", err)
	}
	if _, err := svc.GetSession(context.Background(), uid, uuid.New()); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("unknown id must get not-found, got %v", err)
	}
	// and the other user's status never shows the first user's data
	status, _ := svc.GetStatus(context.Background(), other)
	if len(status.Sessions) != 0 || len(status.Records) != 0 || status.Tier != 0 {
		t.Fatalf("status leaked another user's data: %+v", status)
	}
}

func TestNameMatchRequirement(t *testing.T) {
	verifiedWithName := func(first, last string) *bytidMock {
		m := newMock(t)
		inner := hostedHandler(m, verifiedBody)
		m.handler = func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/verifications/v_1" {
				writeJSON(w, 200, okEnvelope(`{"id":"v_1","status":"verified","data":{"first_name":"`+first+`","last_name":"`+last+`"}}`))
				return
			}
			inner(w, r)
		}
		return m
	}
	m := verifiedWithName("ADAEZE", "OKAFOR")
	svc, _, uid := newTestService(t, m, Options{RequireNameMatch: true})
	sess := startedSession(t, svc, uid)
	if got, _ := svc.GetSession(context.Background(), uid, sess.ID); got.Status != SessionVerified {
		t.Fatalf("matching name should verify: %+v", got)
	}

	m2 := verifiedWithName("JOHN", "DOE")
	svc2, _, uid2 := newTestService(t, m2, Options{RequireNameMatch: true})
	sess2 := startedSession(t, svc2, uid2)
	got, _ := svc2.GetSession(context.Background(), uid2, sess2.ID)
	if got.Status != SessionRejected || got.TierGranted != 0 {
		t.Fatalf("different name must be rejected: %+v", got)
	}
}

func TestSessionExpiry(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, pendingBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	past := time.Now().Add(-time.Hour)
	st.sessions[sess.ID].ExpiresAt = &past
	got, err := svc.GetSession(context.Background(), uid, sess.ID)
	if err != nil || got.Status != SessionExpired || got.VerificationURL != "" {
		t.Fatalf("expired session not closed: %+v err=%v", got, err)
	}
	if _, created, err := svc.StartSession(context.Background(), uid, StartSessionRequest{}); err != nil || !created {
		t.Fatalf("user should be able to start again after expiry: created=%v err=%v", created, err)
	}
}

// ---- webhook processing ----

func webhookEvent(id, typ, data string) (WebhookEvent, []byte) {
	raw := `{"id":"` + id + `","type":"` + typ + `","created_at":"2026-12-05T10:00:00.000Z","environment":"test","data":` + data + `}`
	return WebhookEvent{ID: id, Type: typ, Data: json.RawMessage(data)}, []byte(raw)
}

func TestWebhookCompletesSessionOnceAndIgnoresDuplicates(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	evt, raw := webhookEvent("evt_1", "kyc.completed", `{"id":"kr_1","reference":"`+sess.Reference+`","status":"completed","outcome":"verified"}`)

	res, err := svc.ProcessWebhook(context.Background(), evt, raw, nil)
	if err != nil || res != "processed" {
		t.Fatalf("res=%q err=%v", res, err)
	}
	if got := st.session(sess.ID); got.Status != SessionVerified || got.TierGranted != 2 {
		t.Fatalf("session not verified: %+v", got)
	}
	res, err = svc.ProcessWebhook(context.Background(), evt, raw, nil)
	if err != nil || res != "duplicate" {
		t.Fatalf("replay: res=%q err=%v", res, err)
	}
	if atomic.LoadInt32(&m.getKRCnt) != 1 {
		t.Fatalf("duplicate event triggered %d provider fetches, want 1", m.getKRCnt)
	}
}

func TestWebhookTrustsProviderNotPayload(t *testing.T) {
	// The (signed) event claims "verified", but Bytid's API says the face did not match.
	m := newMock(t)
	m.handler = hostedHandler(m, completedWith("face_mismatch", ""))
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	evt, raw := webhookEvent("evt_2", "kyc.completed", `{"id":"kr_1","reference":"`+sess.Reference+`","status":"completed","outcome":"verified"}`)
	if _, err := svc.ProcessWebhook(context.Background(), evt, raw, nil); err != nil {
		t.Fatal(err)
	}
	if got := st.session(sess.ID); got.Status != SessionRejected || got.TierGranted != 0 {
		t.Fatalf("payload must not decide the outcome: %+v", got)
	}
	if ok, _, _ := svc.IsVerified(context.Background(), uid); ok {
		t.Fatal("user must not be verified")
	}
}

func TestWebhookUnknownSessionAndUnknownEventAreIgnored(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, _, _ := newTestService(t, m, Options{})
	evt, raw := webhookEvent("evt_3", "kyc.completed", `{"id":"kr_other","reference":"ps-kyc-unknown"}`)
	if res, err := svc.ProcessWebhook(context.Background(), evt, raw, nil); err != nil || res != "ignored" {
		t.Fatalf("unknown session: res=%q err=%v", res, err)
	}
	evt, raw = webhookEvent("evt_4", "webhook.test", `{}`)
	if res, err := svc.ProcessWebhook(context.Background(), evt, raw, nil); err != nil || res != "ignored" {
		t.Fatalf("unknown type: res=%q err=%v", res, err)
	}
	if atomic.LoadInt32(&m.getKRCnt) != 0 {
		t.Fatal("ignored events must not call the provider")
	}
}

func TestWebhookProviderFailureIsRetriedLater(t *testing.T) {
	var down int32 = 1
	m := newMock(t)
	inner := hostedHandler(m, verifiedBody)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/kyc/requests/") && atomic.LoadInt32(&down) == 1 {
			writeJSON(w, 503, errEnvelope("check_unavailable", "paused"))
			return
		}
		inner(w, r)
	}
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	evt, raw := webhookEvent("evt_5", "kyc.completed", `{"id":"kr_1","reference":"`+sess.Reference+`"}`)

	if _, err := svc.ProcessWebhook(context.Background(), evt, raw, nil); err == nil {
		t.Fatal("a provider outage must surface as an error so Bytid retries")
	}
	if st.webhooks["evt_5"] != "failed" {
		t.Fatalf("event should be recorded as failed, got %q", st.webhooks["evt_5"])
	}
	atomic.StoreInt32(&down, 0)
	res, err := svc.ProcessWebhook(context.Background(), evt, raw, nil)
	if err != nil || res != "processed" {
		t.Fatalf("retry: res=%q err=%v", res, err)
	}
	if got := st.session(sess.ID); got.Status != SessionVerified {
		t.Fatalf("session should be verified after retry: %+v", got)
	}
}

func TestOutOfOrderEventsDoNotUndoResult(t *testing.T) {
	m := newMock(t)
	m.handler = hostedHandler(m, verifiedBody)
	svc, st, uid := newTestService(t, m, Options{})
	sess := startedSession(t, svc, uid)
	if _, err := svc.GetSession(context.Background(), uid, sess.ID); err != nil { // result lands via polling first
		t.Fatal(err)
	}
	// a late event now arrives, and the provider (hypothetically) reports something worse
	m.handler = hostedHandler(m, completedWith("liveness_failed", ""))
	evt, raw := webhookEvent("evt_6", "kyc.completed", `{"id":"kr_1","reference":"`+sess.Reference+`"}`)
	if res, err := svc.ProcessWebhook(context.Background(), evt, raw, nil); err != nil || res != "processed" {
		t.Fatalf("res=%q err=%v", res, err)
	}
	if got := st.session(sess.ID); got.Status != SessionVerified || got.TierGranted != 2 {
		t.Fatalf("a finished session must not change: %+v", got)
	}
}

// ---- direct lookups ----

func lookupHandler(m *bytidMock, status, matches string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/identity/") {
			writeJSON(w, 200, okEnvelope(`{"id":"v_9","service":"nin","status":"`+status+`","field_matches":`+matches+`}`))
			return
		}
		writeJSON(w, 404, errEnvelope("not_found", "x"))
	}
}

func ninRequest() VerifyRequest {
	return VerifyRequest{Type: "nin", IDNumber: "12345678901", FirstName: "Adaeze", LastName: "Okafor", DateOfBirth: "1990-01-15"}
}

func TestVerifyLookupSuccessIsTier1(t *testing.T) {
	m := newMock(t)
	m.handler = lookupHandler(m, "verified", `{"first_name":true,"last_name":true,"date_of_birth":true}`)
	svc, st, uid := newTestService(t, m, Options{})
	rec, err := svc.Verify(context.Background(), uid, ninRequest())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != StatusVerified || rec.Tier != TierIDLookup || rec.Provider != "bytid" || rec.ProviderReference != "v_9" || rec.IDNumberLast4 != "8901" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if stored := st.record(uid, "nin"); stored == nil || stored.Tier != 1 {
		t.Fatalf("not stored: %+v", stored)
	}
}

func TestVerifyLookupRejections(t *testing.T) {
	cases := []struct {
		name, status, matches string
	}{
		{"first name mismatch", "verified", `{"first_name":false,"last_name":true,"date_of_birth":true}`},
		{"last name unconfirmed", "verified", `{"first_name":true,"last_name":null,"date_of_birth":true}`},
		{"no field matches at all", "verified", `null`},
		{"dob contradicted", "verified", `{"first_name":true,"last_name":true,"date_of_birth":false}`},
		{"not found", "not_found", `null`},
	}
	for _, c := range cases {
		m := newMock(t)
		m.handler = lookupHandler(m, c.status, c.matches)
		svc, _, uid := newTestService(t, m, Options{})
		rec, err := svc.Verify(context.Background(), uid, ninRequest())
		var in *InputError
		if !errors.As(err, &in) {
			t.Errorf("%s: want InputError, got %v", c.name, err)
		}
		if rec == nil || rec.Status != StatusRejected || rec.Tier != 0 {
			t.Errorf("%s: unexpected record %+v", c.name, rec)
		}
		if ok, _, _ := svc.IsVerified(context.Background(), uid); ok {
			t.Errorf("%s: user must not be verified", c.name)
		}
	}
}

func TestVerifyLookupRegistryOutage(t *testing.T) {
	m := newMock(t)
	m.handler = lookupHandler(m, "failed", `null`)
	svc, _, uid := newTestService(t, m, Options{})
	rec, err := svc.Verify(context.Background(), uid, ninRequest())
	if !errors.Is(err, ErrProviderUnavailable) || rec.Status != StatusFailed || rec.Tier != 0 {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
}

func TestVerifyLookupTimeoutRecoveredByReference(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			writeJSON(w, 503, errEnvelope("internal_error", "boom"))
		case r.Method == http.MethodGet && r.URL.Path == "/verifications":
			writeJSON(w, 200, okEnvelope(`{"items":[{"id":"v_7","status":"verified","field_matches":{"first_name":true,"last_name":true,"date_of_birth":true}}]}`))
		default:
			writeJSON(w, 404, errEnvelope("not_found", "x"))
		}
	}
	svc, _, uid := newTestService(t, m, Options{})
	rec, err := svc.Verify(context.Background(), uid, ninRequest())
	if err != nil || rec.Status != StatusVerified || rec.ProviderReference != "v_7" {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
}

func TestVerifyLookupProviderErrors(t *testing.T) {
	m := newMock(t)
	m.handler = func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, okEnvelope(`{"items":[]}`))
			return
		}
		writeJSON(w, 503, errEnvelope("check_unavailable", "paused"))
	}
	svc, _, uid := newTestService(t, m, Options{})
	rec, err := svc.Verify(context.Background(), uid, ninRequest())
	if !errors.Is(err, ErrProviderUnavailable) || rec.Status != StatusFailed {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}

	m2 := newMock(t)
	m2.handler = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 401, errEnvelope("invalid_api_key", "bad")) }
	svc2, _, uid2 := newTestService(t, m2, Options{})
	rec, err = svc2.Verify(context.Background(), uid2, ninRequest())
	if !errors.Is(err, ErrProviderCredentials) || rec.Status != StatusFailed {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
	if strings.Contains(rec.FailureReason, "bad") || strings.Contains(rec.FailureReason, testKey) {
		t.Fatalf("failure reason leaks provider detail: %q", rec.FailureReason)
	}
}

func TestVerifyInputValidation(t *testing.T) {
	m := newMock(t)
	m.handler = lookupHandler(m, "verified", `{"first_name":true,"last_name":true}`)
	svc, _, uid := newTestService(t, m, Options{})
	bad := []VerifyRequest{
		{Type: "passport", IDNumber: "12345678901", FirstName: "A", LastName: "B"},
		{Type: "nin", IDNumber: "123", FirstName: "A", LastName: "B"},
		{Type: "nin", IDNumber: "1234567890x", FirstName: "A", LastName: "B"},
		{Type: "nin", IDNumber: "12345678901"},
		{Type: "bvn", IDNumber: "12345678901", FirstName: "A", LastName: "B", DateOfBirth: "15/01/1990"},
	}
	for i, req := range bad {
		var in *InputError
		if _, err := svc.Verify(context.Background(), uid, req); !errors.As(err, &in) {
			t.Errorf("case %d: want InputError, got %v", i, err)
		}
	}
	if atomic.LoadInt32(&m.lookupCnt) != 0 {
		t.Fatal("provider must not be called for invalid input")
	}
}

func TestVerifyNameMustMatchAccountWhenRequired(t *testing.T) {
	m := newMock(t)
	m.handler = lookupHandler(m, "verified", `{"first_name":true,"last_name":true}`)
	svc, _, uid := newTestService(t, m, Options{RequireNameMatch: true})
	req := ninRequest()
	req.FirstName, req.LastName = "John", "Doe"
	var in *InputError
	if _, err := svc.Verify(context.Background(), uid, req); !errors.As(err, &in) {
		t.Fatalf("want InputError, got %v", err)
	}
	if atomic.LoadInt32(&m.lookupCnt) != 0 {
		t.Fatal("provider must not be called when the name does not match the account")
	}
}

func TestVerifyNotConfiguredNeverVerifies(t *testing.T) {
	st := newFakeStore()
	uid := st.addUser("Adaeze Okafor", "a@example.com")
	svc := NewService(st, NewBytidClient("", "https://api.bytid.com/v1"), nil, Options{})
	rec, err := svc.Verify(context.Background(), uid, ninRequest())
	if !errors.Is(err, ErrProviderNotConfigured) || rec.Status != StatusFailed {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
	if ok, _, _ := svc.IsVerified(context.Background(), uid); ok {
		t.Fatal("must not be verified without a provider")
	}
}

// ---- helpers ----

func TestTrailingDigits(t *testing.T) {
	cases := map[string]string{"222*****678": "678", "1234567": "4567", "***": "", "": "", "12*34": "34"}
	for in, want := range cases {
		if got := trailingDigits(in, 4); got != want {
			t.Errorf("trailingDigits(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProfileNameMatches(t *testing.T) {
	if !profileNameMatches("Adaeze Test Okafor", "Adaeze", "Okafor") {
		t.Error("first+last present should match")
	}
	if profileNameMatches("Adaeze Okafor", "John", "Okafor") {
		t.Error("different first name must not match")
	}
	if profileNameMatches("Adaeze Okafor", "", "") {
		t.Error("empty names must not match")
	}
}

func TestLimitsForTier(t *testing.T) {
	if d, s := LimitsForTier(0); d != 0 || s != 0 {
		t.Error("tier 0 must not disburse")
	}
	d1, s1 := LimitsForTier(1)
	d2, s2 := LimitsForTier(2)
	if d1 >= d2 || s1 >= s2 || d1 == 0 {
		t.Errorf("limits should grow with tier: %d/%d vs %d/%d", d1, s1, d2, s2)
	}
}
