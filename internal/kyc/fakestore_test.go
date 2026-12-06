package kyc

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
)

// fakeStore is an in-memory Store that mirrors the guarantees the SQL gives:
// per-user scoping, one pending session per user, finalise-once, and a record upsert
// that never weakens an existing verification.
type fakeStore struct {
	mu         sync.Mutex
	profiles   map[uuid.UUID][2]string
	records    map[string]*Record
	events     []string
	sessions   map[uuid.UUID]*Session
	webhooks   map[string]string
	claimCalls int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		profiles: map[uuid.UUID][2]string{}, records: map[string]*Record{},
		sessions: map[uuid.UUID]*Session{}, webhooks: map[string]string{},
	}
}

func (f *fakeStore) addUser(name, email string) uuid.UUID {
	id := uuid.New()
	f.profiles[id] = [2]string{name, email}
	return id
}

func recKey(u uuid.UUID, t string) string { return u.String() + "|" + t }

func (f *fakeStore) upsertLocked(rec *Record) bool {
	k := recKey(rec.UserID, rec.VerificationType)
	if old, ok := f.records[k]; ok && old.Status == StatusVerified {
		if !(rec.Status == StatusVerified && rec.Tier >= old.Tier) {
			return false
		}
	}
	if rec.ID == uuid.Nil {
		rec.ID = uuid.New()
	}
	cp := *rec
	f.records[k] = &cp
	return true
}

func (f *fakeStore) UpsertRecord(_ context.Context, rec *Record, _ string, _ []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.upsertLocked(rec), nil
}

func (f *fakeStore) ListByUser(_ context.Context, userID uuid.UUID) ([]Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Record
	for _, r := range f.records {
		if r.UserID == userID {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeStore) InsertEvent(_ context.Context, _ uuid.UUID, _ *uuid.UUID, eventType, status string, _ any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, eventType+":"+status)
	return nil
}

func (f *fakeStore) ListEvents(context.Context, uuid.UUID, int) ([]VerificationEvent, error) {
	return nil, nil
}

func (f *fakeStore) UserProfile(_ context.Context, userID uuid.UUID) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.profiles[userID]
	return p[0], p[1], nil
}

func (f *fakeStore) ExpireStaleSessions(_ context.Context, userID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == SessionPending && s.ExpiresAt != nil && s.ExpiresAt.Before(time.Now()) {
			s.Status, s.VerificationURL = SessionExpired, ""
		}
	}
	return nil
}

func (f *fakeStore) GetPendingSession(_ context.Context, userID uuid.UUID) (*Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == SessionPending {
			cp := *s
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeStore) CreatePendingSession(_ context.Context, s *Session) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.sessions {
		if o.UserID == s.UserID && o.Status == SessionPending {
			return false, nil
		}
	}
	s.ID, s.Status, s.CreatedAt = uuid.New(), SessionPending, time.Now()
	cp := *s
	f.sessions[s.ID] = &cp
	return true, nil
}

func (f *fakeStore) AttachProviderSession(_ context.Context, id uuid.UUID, providerID, url string, exp *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[id]; ok && s.Status == SessionPending {
		if s.ProviderSessionID == "" {
			s.ProviderSessionID = providerID
		}
		s.VerificationURL, s.ExpiresAt = url, exp
	}
	return nil
}

func (f *fakeStore) FailSession(_ context.Context, id uuid.UUID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[id]; ok && s.Status == SessionPending {
		s.Status, s.FailureReason, s.VerificationURL = SessionFailed, reason, ""
	}
	return nil
}

func (f *fakeStore) GetSession(_ context.Context, userID, id uuid.UUID) (*Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[id]
	if !ok || s.UserID != userID {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (f *fakeStore) FindSessionByProvider(_ context.Context, providerID, reference string) (*Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if (providerID != "" && s.ProviderSessionID == providerID) || (reference != "" && s.Reference == reference) {
			cp := *s
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeStore) ListSessions(_ context.Context, userID uuid.UUID, _ int) ([]Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Session
	for _, s := range f.sessions {
		if s.UserID == userID {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (f *fakeStore) FinalizeSession(_ context.Context, in FinalizeInput) (bool, *Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[in.SessionID]
	if !ok || s.UserID != in.UserID || s.Status != SessionPending {
		return false, nil, nil
	}
	s.Status, s.Outcome, s.TierGranted, s.FailureReason, s.VerificationURL = in.Status, in.Outcome, in.TierGranted, in.FailureReason, ""
	if s.ProviderSessionID == "" {
		s.ProviderSessionID = in.ProviderSessionID
	}
	s.IDType, s.IDNumberMasked, s.FaceMatchStatus, s.LivenessStatus = in.IDType, in.IDNumberMasked, in.FaceMatchStatus, in.LivenessStatus
	s.FaceMatchScore = in.FaceMatchScore
	var written *Record
	if in.Record != nil && f.upsertLocked(in.Record) {
		written = in.Record
	}
	f.events = append(f.events, "kyc.session:"+string(in.Status))
	return true, written, nil
}

func (f *fakeStore) ClaimWebhookEvent(_ context.Context, _, eventKey string, _ []byte, _ map[string]string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claimCalls++
	status, seen := f.webhooks[eventKey]
	if seen && status != "failed" {
		return false, nil
	}
	f.webhooks[eventKey] = "received"
	return true, nil
}

func (f *fakeStore) FinishWebhookEvent(_ context.Context, eventKey, status, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webhooks[eventKey] = status
	return nil
}

func (f *fakeStore) record(u uuid.UUID, t string) *Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.records[recKey(u, t)]
}

func (f *fakeStore) session(id uuid.UUID) *Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[id]; ok {
		cp := *s
		return &cp
	}
	return nil
}

var _ Store = (*fakeStore)(nil)
