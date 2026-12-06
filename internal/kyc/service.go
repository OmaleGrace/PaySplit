package kyc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/notify"
)

// Errors the HTTP layer maps to responses. Provider details are logged, never returned to users.
var (
	ErrProviderNotConfigured = errors.New("kyc provider is not configured")
	ErrProviderCredentials   = errors.New("kyc provider credentials or account problem")
	ErrProviderUnavailable   = errors.New("kyc provider is unavailable")
	ErrProviderRejected      = errors.New("kyc provider rejected the request")
	ErrSessionNotFound       = errors.New("kyc session not found")
)

// InputError is a problem with what the caller sent.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Options are the service settings that come from configuration.
type Options struct {
	// RedirectURL is where Bytid sends the customer after the hosted flow (https only; optional).
	RedirectURL string
	// RequireNameMatch makes PaySplit compare the name on the verified ID with the account name.
	// Sandbox identities all carry the same test name, so this is normally off with sandbox keys.
	RequireNameMatch bool
}

type Service struct {
	store  Store
	bytid  *BytidClient
	notify *notify.Service
	opts   Options
}

func NewService(store Store, bytid *BytidClient, notifier *notify.Service, opts Options) *Service {
	return &Service{store: store, bytid: bytid, notify: notifier, opts: opts}
}

// ---------------------------------------------------------------------------
// Direct NIN / BVN lookup (tier 1)
// ---------------------------------------------------------------------------

// Verify checks a NIN or BVN with Bytid and compares the supplied details with the registry record.
// It never marks a user verified unless Bytid's own response says the ID was found AND the first and
// last names supplied matched the record.
func (s *Service) Verify(ctx context.Context, userID uuid.UUID, req VerifyRequest) (*Record, error) {
	vtype := strings.ToLower(strings.TrimSpace(req.Type))
	if vtype != string(TypeNIN) && vtype != string(TypeBVN) {
		return nil, &InputError{"type must be 'nin' or 'bvn'"}
	}
	idNumber := strings.TrimSpace(req.IDNumber)
	if !isDigits(idNumber) || len(idNumber) != 11 {
		return nil, &InputError{vtype + " must be an 11-digit number"}
	}
	firstName := httpx.CleanString(req.FirstName, 100)
	lastName := httpx.CleanString(req.LastName, 100)
	if firstName == "" || lastName == "" {
		return nil, &InputError{"first_name and last_name are required so the ID can be matched to you"}
	}
	var dob *time.Time
	if strings.TrimSpace(req.DateOfBirth) != "" {
		t, err := time.Parse("2006-01-02", strings.TrimSpace(req.DateOfBirth))
		if err != nil {
			return nil, &InputError{"date_of_birth must be YYYY-MM-DD"}
		}
		dob = &t
	}
	fullName, _, err := s.store.UserProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	if s.opts.RequireNameMatch && !profileNameMatches(fullName, firstName, lastName) {
		return nil, &InputError{"the names supplied must match the name on your PaySplit account"}
	}

	rec := &Record{
		UserID: userID, Provider: "bytid", VerificationType: vtype, IDNumberLast4: last4(idNumber),
		FirstName: firstName, LastName: lastName, DateOfBirth: dob, Status: StatusPending,
	}
	if !s.bytid.Configured() {
		rec.Status = StatusFailed
		rec.FailureReason = "KYC provider is not configured."
		s.persistAttempt(ctx, rec, nil, "kyc.verify", map[string]any{"reason": "provider not configured"})
		return rec, ErrProviderNotConfigured
	}

	in := LookupInput{IDNumber: idNumber, FirstName: firstName, LastName: lastName, Reference: "ps-lookup-" + uuid.NewString()}
	if dob != nil {
		in.DOB = dob.Format("2006-01-02")
	}
	v, err := s.bytid.LookupID(ctx, vtype, in)
	if err != nil {
		var be *BytidError
		if errors.As(err, &be) && be.Temporary() {
			// The call may have gone through before the timeout: ask by reference instead of charging again.
			if found, ferr := s.bytid.FindVerificationByReference(ctx, in.Reference); ferr == nil && found != nil {
				v, err = found, nil
			}
		}
	}
	if err != nil {
		mapped := s.mapProviderError("lookup", err)
		rec.Status = StatusFailed
		rec.FailureReason = safeReason(mapped)
		s.persistAttempt(ctx, rec, nil, "kyc.verify", map[string]any{"error": rec.FailureReason})
		return rec, mapped
	}

	meta := lookupMetadata(v)
	switch v.Status {
	case "verified":
		if lookupMatches(v.FieldMatches, dob != nil) {
			rec.Status = StatusVerified
			rec.Tier = TierIDLookup
			rec.VerifiedAt = ptrTime(time.Now())
			rec.ProviderReference = v.ID
		} else {
			rec.Status = StatusRejected
			rec.FailureReason = "The details supplied did not match the official record."
			rec.ProviderReference = v.ID
		}
	case "not_found":
		rec.Status = StatusRejected
		rec.FailureReason = "No record was found for that ID number."
		rec.ProviderReference = v.ID
	default: // "failed": registry outage on Bytid's side, nothing proven either way
		rec.Status = StatusFailed
		rec.FailureReason = "The identity registry could not be reached. Please try again later."
		rec.ProviderReference = v.ID
	}
	s.persistAttempt(ctx, rec, meta, "kyc.verify", map[string]any{"type": vtype, "tier": rec.Tier, "provider_status": v.Status})
	s.notifyKYCStatus(ctx, userID, rec)
	if rec.Status == StatusFailed {
		return rec, fmt.Errorf("%w: %s", ErrProviderUnavailable, rec.FailureReason)
	}
	if rec.Status == StatusRejected {
		return rec, &InputError{rec.FailureReason}
	}
	return rec, nil
}

func (s *Service) persistAttempt(ctx context.Context, rec *Record, meta []byte, event string, details map[string]any) {
	applied, err := s.store.UpsertRecord(ctx, rec, "", meta)
	if err != nil {
		slog.Error("kyc: could not store attempt", "user_id", rec.UserID, "error", err)
		return
	}
	var recID *uuid.UUID
	if applied {
		id := rec.ID
		recID = &id
	}
	if err := s.store.InsertEvent(ctx, rec.UserID, recID, event, string(rec.Status), details); err != nil {
		slog.Error("kyc: could not store event", "user_id", rec.UserID, "error", err)
	}
}

// lookupMatches: both names must be confirmed by Bytid; a date of birth that was sent must not be contradicted.
func lookupMatches(fm *FieldMatches, dobSent bool) bool {
	if fm == nil || fm.FirstName == nil || !*fm.FirstName || fm.LastName == nil || !*fm.LastName {
		return false
	}
	if dobSent && fm.DateOfBirth != nil && !*fm.DateOfBirth {
		return false
	}
	return true
}

// lookupMetadata keeps only non-identifying facts about a lookup.
func lookupMetadata(v *Verification) []byte {
	m := map[string]any{
		"service": v.Service, "status": v.Status, "verification_id": v.ID,
		"field_matches": v.FieldMatches, "face_match": v.FaceMatch,
	}
	b, _ := json.Marshal(m)
	return b
}

// ---------------------------------------------------------------------------
// Hosted verification sessions (liveness + face match, tier 2)
// ---------------------------------------------------------------------------

var allowedIDTypes = map[string]bool{"nin": true, "bvn": true}

func normalizeIDTypes(in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{"nin", "bvn"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range in {
		t = strings.ToLower(strings.TrimSpace(t))
		if !allowedIDTypes[t] {
			return nil, &InputError{"id_types may only contain 'nin' and 'bvn'"}
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

// StartSession creates a hosted Bytid verification for the user. A user has at most one open
// session; calling this again returns it instead of creating (and paying for) another.
// The boolean is true when a new session was created.
func (s *Service) StartSession(ctx context.Context, userID uuid.UUID, req StartSessionRequest) (*Session, bool, error) {
	idTypes, err := normalizeIDTypes(req.IDTypes)
	if err != nil {
		return nil, false, err
	}
	if !s.bytid.Configured() {
		return nil, false, ErrProviderNotConfigured
	}
	if err := s.store.ExpireStaleSessions(ctx, userID); err != nil {
		return nil, false, err
	}
	if pending, err := s.store.GetPendingSession(ctx, userID); err != nil {
		return nil, false, err
	} else if pending != nil {
		return pending, false, nil
	}
	fullName, _, err := s.store.UserProfile(ctx, userID)
	if err != nil {
		return nil, false, err
	}

	sess := &Session{UserID: userID, Provider: "bytid", Reference: "ps-kyc-" + uuid.NewString(), IDTypes: idTypes}
	created, err := s.store.CreatePendingSession(ctx, sess)
	if err != nil {
		return nil, false, err
	}
	if !created { // lost a race with a concurrent request
		pending, err := s.store.GetPendingSession(ctx, userID)
		if err != nil {
			return nil, false, err
		}
		if pending == nil {
			return nil, false, errors.New("could not create verification session")
		}
		return pending, false, nil
	}

	kr, err := s.bytid.CreateKYCRequest(ctx, CreateKYCRequestInput{
		Reference: sess.Reference, IDTypes: idTypes, CustomerName: fullName, RedirectURL: s.opts.RedirectURL,
	})
	if err != nil {
		mapped := s.mapProviderError("create session", err)
		reason := safeReason(mapped)
		if ferr := s.store.FailSession(ctx, sess.ID, reason); ferr != nil {
			slog.Error("kyc: could not fail session", "session_id", sess.ID, "error", ferr)
		}
		_ = s.store.InsertEvent(ctx, userID, nil, "kyc.session_start_failed", string(SessionFailed), map[string]any{"session_id": sess.ID, "reason": reason})
		return nil, false, mapped
	}
	var expires *time.Time
	if t, perr := time.Parse(time.RFC3339Nano, kr.ExpiresAt); perr == nil {
		expires = &t
	}
	if err := s.store.AttachProviderSession(ctx, sess.ID, kr.ID, kr.URL, expires); err != nil {
		return nil, false, err
	}
	_ = s.store.InsertEvent(ctx, userID, nil, "kyc.session_started", string(SessionPending), map[string]any{"session_id": sess.ID})
	sess.ProviderSessionID, sess.VerificationURL, sess.ExpiresAt, sess.Status = kr.ID, kr.URL, expires, SessionPending
	return sess, true, nil
}

// GetSession returns one of the caller's sessions. While it is pending it asks Bytid for the current
// state, so the user (or the app after the redirect) sees the result even if a webhook is delayed.
// Another user's session is indistinguishable from a missing one.
func (s *Service) GetSession(ctx context.Context, userID, id uuid.UUID) (*Session, error) {
	sess, err := s.store.GetSession(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, ErrSessionNotFound
	}
	if sess.Status == SessionPending {
		if sess.ExpiresAt != nil && time.Now().After(*sess.ExpiresAt) {
			_ = s.store.ExpireStaleSessions(ctx, userID)
		} else if sess.ProviderSessionID != "" && s.bytid.Configured() {
			if kr, kerr := s.bytid.GetKYCRequest(ctx, sess.ProviderSessionID); kerr != nil {
				slog.Warn("kyc: status refresh failed", "session_id", sess.ID, "error", kerr)
			} else if aerr := s.applyKYCRequest(ctx, sess, kr); aerr != nil {
				slog.Warn("kyc: could not apply provider result", "session_id", sess.ID, "error", aerr)
			}
		}
		if again, gerr := s.store.GetSession(ctx, userID, id); gerr == nil && again != nil {
			sess = again
		}
	}
	if sess.Status != SessionPending {
		sess.VerificationURL = ""
	}
	return sess, nil
}

// applyKYCRequest turns Bytid's authoritative answer into PaySplit state. It only ever acts on data
// fetched from Bytid with our API key (never on a webhook body or a client request), and it only
// moves a pending session forward, so replays and out-of-order calls cannot undo a result.
func (s *Service) applyKYCRequest(ctx context.Context, sess *Session, kr *KYCRequest) error {
	if sess.Status != SessionPending {
		return nil
	}
	if kr.Reference != sess.Reference {
		return fmt.Errorf("provider reference mismatch for session %s", sess.ID)
	}
	switch kr.Status {
	case "pending":
		return nil
	case "expired":
		return s.finish(ctx, sess, FinalizeInput{Status: SessionExpired, Outcome: "expired", ProviderSessionID: kr.ID, FailureReason: "verification link expired"}, nil)
	case "completed":
	default:
		return nil // unknown status: leave pending rather than guess
	}

	in := FinalizeInput{
		Outcome: kr.Outcome, ProviderSessionID: kr.ID, IDNumberMasked: kr.IDNumber,
		Metadata: sessionMetadata(kr),
	}
	if t := strings.ToLower(kr.IDType); allowedIDTypes[t] {
		in.IDType = t
	}
	if kr.Liveness != nil {
		in.LivenessStatus = kr.Liveness.Status
	}
	if kr.Verification != nil {
		in.ProviderVerificationID = kr.Verification.ID
		if fm := kr.Verification.FaceMatch; fm != nil {
			in.FaceMatchStatus = fm.Status
			score := int(fm.Score + 0.5)
			in.FaceMatchScore = &score
		}
	}

	switch kr.Outcome {
	case "verified":
		if ok, why := hostedResultTrusted(kr); !ok {
			in.Status, in.FailureReason = SessionRejected, "provider result did not meet PaySplit's requirements: "+why
			slog.Warn("kyc: provider said verified but result is inconsistent", "session_id", sess.ID, "why", why)
			break
		}
		if s.opts.RequireNameMatch {
			v, err := s.bytid.GetVerification(ctx, kr.Verification.ID)
			if err != nil {
				return fmt.Errorf("fetch verification for name check: %w", err) // transient: retried by webhook retries / next poll
			}
			fullName, _, perr := s.store.UserProfile(ctx, sess.UserID)
			if perr != nil {
				return perr
			}
			if v.Data == nil || !profileNameMatches(fullName, v.Data.FirstName, v.Data.LastName) {
				in.Status, in.FailureReason = SessionRejected, "the name on the verified ID does not match the account name"
				break
			}
		}
		in.Status, in.TierGranted = SessionVerified, TierFaceMatched
	case "error":
		in.Status, in.FailureReason = SessionFailed, "the verification provider reported an error"
	case "":
		return fmt.Errorf("provider returned a completed session without an outcome")
	default:
		in.Status, in.FailureReason = SessionRejected, outcomeReason(kr.Outcome)
	}

	rec := (*Record)(nil)
	if in.IDType != "" {
		rec = &Record{
			UserID: sess.UserID, Provider: "bytid", VerificationType: in.IDType,
			IDNumberLast4: trailingDigits(in.IDNumberMasked, 4), IDNumberMasked: in.IDNumberMasked,
			ProviderReference: in.ProviderVerificationID, FailureReason: in.FailureReason,
		}
		if in.Status == SessionVerified {
			rec.Status, rec.Tier, rec.VerifiedAt = StatusVerified, TierFaceMatched, ptrTime(time.Now())
		} else if in.Status == SessionFailed {
			rec.Status = StatusFailed
		} else {
			rec.Status = StatusRejected
		}
	}
	return s.finish(ctx, sess, in, rec)
}

func (s *Service) finish(ctx context.Context, sess *Session, in FinalizeInput, rec *Record) error {
	in.SessionID, in.UserID, in.Record = sess.ID, sess.UserID, rec
	applied, written, err := s.store.FinalizeSession(ctx, in)
	if err != nil {
		return err
	}
	if !applied {
		return nil // someone else finalised first; nothing to do
	}
	sess.Status = in.Status
	if in.Status == SessionExpired {
		return nil // nothing to tell the user: they can simply start a new session
	}
	n := &Record{Status: StatusRejected, VerificationType: in.IDType, Tier: in.TierGranted, FailureReason: in.FailureReason}
	switch in.Status {
	case SessionVerified:
		n.Status = StatusVerified
	case SessionFailed:
		n.Status = StatusFailed
	}
	if written != nil {
		n.ID = written.ID
	}
	s.notifyKYCStatus(ctx, sess.UserID, n)
	return nil
}

// hostedResultTrusted re-checks every claim we rely on, instead of trusting the single "verified" word.
func hostedResultTrusted(kr *KYCRequest) (bool, string) {
	switch {
	case kr.Status != "completed":
		return false, "session not completed"
	case !allowedIDTypes[strings.ToLower(kr.IDType)]:
		return false, "unsupported ID type"
	case kr.Verification == nil || kr.Verification.ID == "" || kr.Verification.Status != "verified":
		return false, "ID not verified"
	case kr.Verification.FaceMatch == nil || kr.Verification.FaceMatch.Status != "matched":
		return false, "face did not match the ID photo"
	case kr.Verification.FaceMatch.Liveness != "passed":
		return false, "face match was not tied to a passed liveness check"
	case kr.Liveness == nil || kr.Liveness.Status != "passed":
		return false, "liveness check not passed"
	}
	return true, ""
}

func sessionMetadata(kr *KYCRequest) []byte {
	m := map[string]any{
		"environment": kr.Environment, "outcome": kr.Outcome, "attempts": kr.Attempts,
		"id_types": kr.IDTypes, "id_type": kr.IDType,
	}
	if kr.Verification != nil {
		m["verification"] = map[string]any{"id": kr.Verification.ID, "status": kr.Verification.Status, "face_match": kr.Verification.FaceMatch}
	}
	if kr.Liveness != nil {
		m["liveness"] = kr.Liveness
	}
	b, _ := json.Marshal(m)
	return b
}

func outcomeReason(outcome string) string {
	switch outcome {
	case "face_mismatch":
		return "Your face did not match the photo on the ID."
	case "face_unavailable":
		return "No usable photo was available on the ID record to compare your face with."
	case "not_found":
		return "No record was found for that ID number."
	case "liveness_failed":
		return "The liveness (live selfie) check was not passed."
	case "document_rejected", "document_mismatch":
		return "The ID document photo could not be accepted."
	}
	return "Verification was not successful (" + outcome + ")."
}

// ---------------------------------------------------------------------------
// Webhooks
// ---------------------------------------------------------------------------

// WebhookEvent is the envelope Bytid POSTs. Events never carry identity data.
type WebhookEvent struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	CreatedAt   string          `json:"created_at"`
	Environment string          `json:"environment"`
	Data        json.RawMessage `json:"data"`
}

// ProcessWebhook handles one signature-verified event exactly once. It returns "processed",
// "ignored" or "duplicate"; any error means "please retry" (the handler answers 5xx).
func (s *Service) ProcessWebhook(ctx context.Context, evt WebhookEvent, raw []byte, headers map[string]string) (string, error) {
	claimed, err := s.store.ClaimWebhookEvent(ctx, evt.Type, evt.ID, raw, headers)
	if err != nil {
		return "", err
	}
	if !claimed {
		return "duplicate", nil
	}
	result := "processed"
	var perr error
	switch evt.Type {
	case "kyc.completed":
		perr = s.handleKYCCompleted(ctx, evt.Data)
		if errors.Is(perr, ErrSessionNotFound) {
			result, perr = "ignored", nil
		}
	default:
		result = "ignored" // verification.completed etc. are not used by PaySplit's flows
	}
	if perr != nil {
		_ = s.store.FinishWebhookEvent(ctx, evt.ID, "failed", perr.Error())
		return "", perr
	}
	if err := s.store.FinishWebhookEvent(ctx, evt.ID, result, ""); err != nil {
		slog.Error("kyc: could not mark webhook event", "event", evt.ID, "error", err)
	}
	return result, nil
}

func (s *Service) handleKYCCompleted(ctx context.Context, data json.RawMessage) error {
	var d struct {
		ID        string `json:"id"`
		Reference string `json:"reference"`
	}
	if err := json.Unmarshal(data, &d); err != nil || (d.ID == "" && d.Reference == "") {
		return ErrSessionNotFound
	}
	sess, err := s.store.FindSessionByProvider(ctx, d.ID, d.Reference)
	if err != nil {
		return err
	}
	if sess == nil {
		return ErrSessionNotFound
	}
	if sess.Status != SessionPending {
		return nil // duplicate / late event for a finished session
	}
	providerID := sess.ProviderSessionID
	if providerID == "" {
		providerID = d.ID
	}
	if providerID == "" {
		return ErrSessionNotFound
	}
	// The webhook only says "something finished". The decision comes from asking Bytid directly.
	kr, err := s.bytid.GetKYCRequest(ctx, providerID)
	if err != nil {
		return fmt.Errorf("fetch verification from provider: %w", err)
	}
	return s.applyKYCRequest(ctx, sess, kr)
}

// ---------------------------------------------------------------------------
// Status, limits
// ---------------------------------------------------------------------------

func (s *Service) GetStatus(ctx context.Context, userID uuid.UUID) (*StatusResponse, error) {
	records, err := s.store.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	sessions, err := s.store.ListSessions(ctx, userID, 5)
	if err != nil {
		return nil, err
	}
	status := StatusPending
	tier := 0
	for _, r := range records {
		if r.Status == StatusVerified && r.Tier > tier {
			tier = r.Tier
		}
		if r.Status == StatusVerified {
			status = StatusVerified
		} else if status != StatusVerified && r.Status == StatusFailed {
			status = StatusFailed
		} else if status == StatusPending && r.Status == StatusRejected {
			status = StatusRejected
		}
	}
	daily, single := LimitsForTier(tier)
	return &StatusResponse{
		UserID: userID, KYCStatus: status, Tier: tier,
		DailyLimitKobo: daily, SingleLimitKobo: single,
		Records: records, Sessions: sessions,
	}, nil
}

func (s *Service) ListEvents(ctx context.Context, userID uuid.UUID) ([]VerificationEvent, error) {
	return s.store.ListEvents(ctx, userID, 50)
}

func (s *Service) IsVerified(ctx context.Context, userID uuid.UUID) (bool, int, error) {
	st, err := s.GetStatus(ctx, userID)
	if err != nil {
		return false, 0, err
	}
	return st.Tier > 0 && st.KYCStatus == StatusVerified, st.Tier, nil
}

// LimitsForTier returns (dailyLimitKobo, singleTransferLimitKobo).
func LimitsForTier(tier int) (int64, int64) {
	switch {
	case tier >= 2:
		return 5_000_000 * 100, 2_000_000 * 100 // Tier 2: 5M daily, 2M single
	case tier == 1:
		return 500_000 * 100, 200_000 * 100 // Tier 1: 500k daily, 200k single
	default:
		return 0, 0 // Unverified: no disbursement
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// mapProviderError logs the real cause and returns a sentinel the HTTP layer can map safely.
func (s *Service) mapProviderError(op string, err error) error {
	if errors.Is(err, ErrNotConfigured) {
		return ErrProviderNotConfigured
	}
	var be *BytidError
	if errors.As(err, &be) {
		slog.Error("kyc: bytid call failed", "op", op, "http_status", be.HTTPStatus, "code", be.Code, "request_id", be.RequestID, "message", be.Message)
		switch {
		case be.IsCredentialProblem():
			return ErrProviderCredentials
		case be.Temporary():
			return ErrProviderUnavailable
		default:
			return ErrProviderRejected
		}
	}
	slog.Error("kyc: unexpected provider error", "op", op, "error", err)
	return ErrProviderUnavailable
}

func safeReason(err error) string {
	switch {
	case errors.Is(err, ErrProviderNotConfigured):
		return "KYC provider is not configured."
	case errors.Is(err, ErrProviderRejected):
		return "The KYC provider rejected the request."
	default:
		return "The KYC provider is temporarily unavailable. Please try again shortly."
	}
}

// profileNameMatches: every word of the first and last name must appear in the account name.
func profileNameMatches(accountName, first, last string) bool {
	have := map[string]bool{}
	for _, w := range strings.Fields(normName(accountName)) {
		have[w] = true
	}
	words := append(strings.Fields(normName(first)), strings.Fields(normName(last))...)
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if !have[w] {
			return false
		}
	}
	return true
}

func normName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(s), " ")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

// trailingDigits returns up to n digits from the end of a masked id such as "222*****678".
func trailingDigits(masked string, n int) string {
	end := len(masked)
	start := end
	for start > 0 && end-start < n && masked[start-1] >= '0' && masked[start-1] <= '9' {
		start--
	}
	return masked[start:end]
}

func ptrTime(t time.Time) *time.Time { return &t }

func (s *Service) notifyKYCStatus(ctx context.Context, userID uuid.UUID, rec *Record) {
	if s.notify == nil || rec == nil {
		return
	}
	_, email, err := s.store.UserProfile(ctx, userID)
	if err != nil {
		slog.Error("kyc notify: failed to load user", "user_id", userID, "error", err)
		return
	}
	kind := strings.ToUpper(rec.VerificationType)
	if kind == "" {
		kind = "identity"
	}
	title := "PaySplit: KYC status update"
	body := fmt.Sprintf("Your KYC (%s) status is: %s.", kind, rec.Status)
	if rec.Status == StatusVerified {
		body = fmt.Sprintf("Your %s verification was successful. Your account is now tier %d.", kind, rec.Tier)
	} else if rec.FailureReason != "" {
		body = fmt.Sprintf("Your %s verification status is %s. Reason: %s", kind, rec.Status, rec.FailureReason)
	}
	data := map[string]any{"kyc_record_id": rec.ID, "status": rec.Status, "type": rec.VerificationType, "tier": rec.Tier}
	s.notify.Send(ctx, userID, notify.ChannelEmail, "kyc.status", title, body, data, email)
	s.notify.Send(ctx, userID, notify.ChannelInApp, "kyc.status", title, body, data, "")
}

// MarshalSafeRecord removes sensitive fields for logs.
func MarshalSafeRecord(r *Record) string { b, _ := json.Marshal(r); return string(b) }
