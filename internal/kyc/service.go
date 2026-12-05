package kyc

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/crypto"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/notify"
)

type Service struct {
	repo   *Repository
	dojah  *DojahClient
	notify *notify.Service
	pool   *pgxpool.Pool
}

func NewService(repo *Repository, dojah *DojahClient, notifier *notify.Service, pool *pgxpool.Pool) *Service {
	return &Service{repo: repo, dojah: dojah, notify: notifier, pool: pool}
}

func (s *Service) Verify(ctx context.Context, userID uuid.UUID, req VerifyRequest) (*Record, error) {
	vtype := strings.ToLower(strings.TrimSpace(req.Type))
	if vtype != string(TypeNIN) && vtype != string(TypeBVN) {
		return nil, fmt.Errorf("type must be 'nin' or 'bvn'")
	}
	idNumber := strings.TrimSpace(req.IDNumber)
	if !isDigits(idNumber) || (vtype == "nin" && len(idNumber) != 11) || (vtype == "bvn" && len(idNumber) != 11) {
		return nil, fmt.Errorf("%s must be an 11-digit number", vtype)
	}
	firstName := httpx.CleanString(req.FirstName, 100)
	lastName := httpx.CleanString(req.LastName, 100)
	var dob *time.Time
	if strings.TrimSpace(req.DateOfBirth) != "" {
		t, err := time.Parse("2006-01-02", strings.TrimSpace(req.DateOfBirth))
		if err != nil {
			return nil, fmt.Errorf("date_of_birth must be YYYY-MM-DD")
		}
		dob = &t
	}

	rec := &Record{
		UserID:           userID,
		Provider:         "dojah",
		VerificationType: vtype,
		IDNumberLast4:    last4(idNumber),
		FirstName:        firstName,
		LastName:         lastName,
		DateOfBirth:      dob,
		Status:           StatusPending,
		Tier:             0,
	}
	idHash := crypto.SHA256Hex(vtype + ":" + idNumber)

	if s.dojah == nil || !s.dojah.configured() {
		rec.Status = StatusFailed
		rec.FailureReason = "KYC provider is not configured. Set DOJAH_APP_ID and DOJAH_SECRET_KEY."
		if err := s.repo.UpsertRecord(ctx, rec, idHash, nil); err != nil {
			return nil, err
		}
		_ = s.repo.InsertEvent(ctx, userID, &rec.ID, "kyc.verify", string(rec.Status), map[string]any{"reason": rec.FailureReason})
		s.notifyKYCStatus(ctx, userID, rec)
		return rec, fmt.Errorf("dojah is not configured")
	}

	var (
		raw               []byte
		err               error
		match             bool
		providerNameFirst string
		providerNameLast  string
		providerDOB       string
	)
	switch VerificationType(vtype) {
	case TypeNIN:
		var resp *NINLookupResponse
		resp, raw, err = s.dojah.LookupNIN(ctx, idNumber)
		if err == nil && resp != nil {
			providerNameFirst = resp.Entity.FirstName
			providerNameLast = resp.Entity.LastName
			providerDOB = resp.Entity.DateOfBirth
			match = namesMatch(firstName, lastName, providerNameFirst, providerNameLast) && dobMatch(dob, providerDOB)
			if firstName == "" && lastName == "" {
				// Allow verification by provider lookup alone when no names supplied.
				match = strings.TrimSpace(providerNameFirst) != "" || strings.TrimSpace(providerNameLast) != ""
			}
		}
	case TypeBVN:
		var resp *BVNLookupResponse
		resp, raw, err = s.dojah.LookupBVN(ctx, idNumber)
		if err == nil && resp != nil {
			providerNameFirst = resp.Entity.FirstName
			providerNameLast = resp.Entity.LastName
			providerDOB = resp.Entity.DateOfBirth
			match = namesMatch(firstName, lastName, providerNameFirst, providerNameLast) && dobMatch(dob, providerDOB)
			if firstName == "" && lastName == "" {
				match = strings.TrimSpace(providerNameFirst) != "" || strings.TrimSpace(providerNameLast) != ""
			}
		}
	}

	if err != nil {
		rec.Status = StatusFailed
		rec.FailureReason = sanitizeProviderError(err.Error())
		if err := s.repo.UpsertRecord(ctx, rec, idHash, raw); err != nil {
			return nil, err
		}
		_ = s.repo.InsertEvent(ctx, userID, &rec.ID, "kyc.verify", string(rec.Status), map[string]any{"error": rec.FailureReason})
		s.notifyKYCStatus(ctx, userID, rec)
		return rec, fmt.Errorf("kyc verification failed: %s", rec.FailureReason)
	}

	if !match {
		rec.Status = StatusRejected
		rec.FailureReason = "Identity details did not match provider records"
		rec.Tier = 0
	} else {
		rec.Status = StatusVerified
		rec.VerifiedAt = ptrTime(time.Now())
		rec.Tier = tierForType(VerificationType(vtype))
		rec.FailureReason = ""
	}
	// Store provider names/dob if user didn't supply them.
	if rec.FirstName == "" {
		rec.FirstName = httpx.CleanString(providerNameFirst, 100)
	}
	if rec.LastName == "" {
		rec.LastName = httpx.CleanString(providerNameLast, 100)
	}
	if rec.DateOfBirth == nil && providerDOB != "" {
		if t, e := parseProviderDOB(providerDOB); e == nil {
			rec.DateOfBirth = &t
		}
	}

	if err := s.repo.UpsertRecord(ctx, rec, idHash, raw); err != nil {
		return nil, err
	}
	_ = s.repo.InsertEvent(ctx, userID, &rec.ID, "kyc.verify", string(rec.Status), map[string]any{
		"type":  vtype,
		"tier":  rec.Tier,
		"match": match,
	})
	s.notifyKYCStatus(ctx, userID, rec)
	return rec, nil
}

func (s *Service) GetStatus(ctx context.Context, userID uuid.UUID) (*StatusResponse, error) {
	records, err := s.repo.ListByUser(ctx, userID)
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
		Records: records,
	}, nil
}

func (s *Service) ListEvents(ctx context.Context, userID uuid.UUID) ([]VerificationEvent, error) {
	return s.repo.ListEvents(ctx, userID, 50)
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

func tierForType(t VerificationType) int {
	switch t {
	case TypeBVN:
		return 2
	case TypeNIN:
		return 1
	default:
		return 0
	}
}

func namesMatch(inputFirst, inputLast, provFirst, provLast string) bool {
	nf := normName(inputFirst)
	nl := normName(inputLast)
	pf := normName(provFirst)
	pl := normName(provLast)
	if nf == "" && nl == "" {
		return true
	}
	// allow swapped first/last and partial match when one side provided
	if nf != "" && nl != "" {
		return (nf == pf && nl == pl) || (nf == pl && nl == pf) || (containsName(pf, nf) && containsName(pl, nl)) || (containsName(pl, nf) && containsName(pf, nl))
	}
	// single name provided: match either
	if nf != "" {
		return containsName(pf, nf) || containsName(pl, nf)
	}
	return containsName(pf, nl) || containsName(pl, nl)
}

func dobMatch(input *time.Time, provider string) bool {
	if input == nil || strings.TrimSpace(provider) == "" {
		return true // don't fail if one side missing; other checks apply
	}
	t, err := parseProviderDOB(provider)
	if err != nil {
		return true
	}
	return input.Format("2006-01-02") == t.Format("2006-01-02")
}

func parseProviderDOB(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02", "02-Jan-2006", "02/01/2006", "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported dob format")
}

func normName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	parts := strings.Fields(s)
	return strings.Join(parts, " ")
}
func containsName(haystack, needle string) bool {
	if haystack == "" || needle == "" {
		return false
	}
	return haystack == needle || strings.Contains(haystack, needle) || strings.Contains(needle, haystack)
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
func ptrTime(t time.Time) *time.Time { return &t }
func sanitizeProviderError(s string) string {
	// Avoid leaking provider internals; keep it short.
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func (s *Service) notifyKYCStatus(ctx context.Context, userID uuid.UUID, rec *Record) {
	if s.notify == nil || rec == nil || s.pool == nil {
		return
	}
	var email string
	if err := s.pool.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&email); err != nil {
		slog.Error("kyc notify: failed to load user email", "user_id", userID, "error", err)
		return
	}
	title := "PaySplit: KYC status update"
	body := fmt.Sprintf("Your KYC (%s) status is: %s.", strings.ToUpper(rec.VerificationType), rec.Status)
	if rec.Status == StatusVerified {
		body = fmt.Sprintf("Your %s verification was successful. Your account is now tier %d.", strings.ToUpper(rec.VerificationType), rec.Tier)
	} else if rec.FailureReason != "" {
		body = fmt.Sprintf("Your %s verification status is %s. Reason: %s", strings.ToUpper(rec.VerificationType), rec.Status, rec.FailureReason)
	}
	data := map[string]any{"kyc_record_id": rec.ID, "status": rec.Status, "type": rec.VerificationType, "tier": rec.Tier}
	s.notify.Send(ctx, userID, notify.ChannelEmail, "kyc.status", title, body, data, email)
	s.notify.Send(ctx, userID, notify.ChannelInApp, "kyc.status", title, body, data, "")
}

// MarshalSafeRecord removes sensitive fields for logs.
func MarshalSafeRecord(r *Record) string { b, _ := json.Marshal(r); return string(b) }
