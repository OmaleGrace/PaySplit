package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/recoding/paysplit/internal/audit"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/payments"
)

const (
	// Sandbox guard rails for admin test pay-ins (kobo).
	MinAdminPayinKobo int64 = 100_00
	MaxAdminPayinKobo int64 = 10_000_000_00
)

// PayinEligibility reports whether a user may receive an admin-initiated pay-in (FR-30/FR-32):
// they must be KYC-verified AND hold an active, provisioned salary account.
func PayinEligibility(kycVerified bool, salaryStatus string) (bool, string) {
	switch {
	case !kycVerified:
		return false, "User has not completed KYC verification"
	case salaryStatus == "":
		return false, "User has no provisioned salary account"
	case salaryStatus != "active":
		return false, "Salary account is not active (status: " + salaryStatus + ")"
	}
	return true, ""
}

// ValidatePayinAmount enforces the sandbox min/max.
func ValidatePayinAmount(kobo int64) error {
	if kobo < MinAdminPayinKobo || kobo > MaxAdminPayinKobo {
		return fmt.Errorf("amount_kobo must be between %d and %d", MinAdminPayinKobo, MaxAdminPayinKobo)
	}
	return nil
}

type createPayinRequest struct {
	UserID     string `json:"user_id"`
	AmountKobo int64  `json:"amount_kobo"`
}

// CreatePayin starts a sandbox salary pay-in through Paystack test mode. Nothing is credited here:
// the admin completes the hosted Paystack test checkout, Paystack calls our signed webhook, and the
// *same* charge.success path used for customer salary confirms the pay-in and runs the split.
func (h *Handler) CreatePayin(w http.ResponseWriter, r *http.Request) {
	adminID, _ := auth.UserIDFromContext(r.Context())
	var req createPayinRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	userID, err := uuid.Parse(req.UserID)
	if err != nil {
		httpx.Error(w, r, 400, "validation_error", "user_id must be a valid UUID", nil)
		return
	}
	if err := ValidatePayinAmount(req.AmountKobo); err != nil {
		httpx.Error(w, r, 400, "validation_error", err.Error(), nil)
		return
	}
	idem := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idem) > 120 {
		httpx.Error(w, r, 400, "validation_error", "Idempotency-Key too long", nil)
		return
	}
	if h.paystack == nil || h.paystack.SecretKey == "" {
		httpx.Error(w, r, 503, "provider_unavailable", "Payment provider is not configured", nil)
		return
	}

	// Replay: same admin + same Idempotency-Key returns the original run, never a second one.
	if idem != "" {
		if run, e := h.loadRun(r.Context(), `WHERE r.admin_id=$1 AND r.idempotency_key=$2`, adminID, idem); e == nil && run != nil {
			httpx.JSON(w, http.StatusOK, run)
			return
		}
	}

	var email string
	var verified bool
	var salaryID uuid.UUID
	var salaryStatus string
	err = h.pool.QueryRow(r.Context(), `SELECT u.email, EXISTS(SELECT 1 FROM kyc_records k WHERE k.user_id=u.id AND k.status='verified'),
		COALESCE(s.id,'00000000-0000-0000-0000-000000000000'::uuid), COALESCE(s.status,'')
		FROM users u LEFT JOIN salary_accounts s ON s.user_id=u.id WHERE u.id=$1 AND u.is_active`, userID).Scan(&email, &verified, &salaryID, &salaryStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, r, 404, "not_found", "User not found", nil)
		return
	}
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if ok, reason := PayinEligibility(verified, salaryStatus); !ok {
		httpx.Error(w, r, 422, "user_not_eligible", reason, nil)
		return
	}

	runID := uuid.New()
	reference := "adm_" + strings.ReplaceAll(runID.String(), "-", "")
	_, err = h.pool.Exec(r.Context(), `INSERT INTO admin_payin_runs(id,admin_id,user_id,salary_account_id,provider_reference,amount_kobo,idempotency_key) VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,''))`,
		runID, adminID, userID, salaryID, reference, req.AmountKobo, idem)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && idem != "" { // concurrent replay
			if run, e := h.loadRun(r.Context(), `WHERE r.admin_id=$1 AND r.idempotency_key=$2`, adminID, idem); e == nil && run != nil {
				httpx.JSON(w, http.StatusOK, run)
				return
			}
		}
		httpx.InternalError(w, r, err)
		return
	}

	init, err := h.paystack.InitializeTransaction(r.Context(), payments.InitializeTransactionRequest{
		Email: email, Amount: req.AmountKobo, Currency: "NGN", Reference: reference, CallbackURL: h.callbackURL,
		Metadata: map[string]any{"user_id": userID.String(), "admin_payin_run_id": runID.String(), "admin_id": adminID.String(), "purpose": "admin_test_salary_payin"},
	})
	if err != nil {
		_, _ = h.pool.Exec(r.Context(), `UPDATE admin_payin_runs SET status='failed', failure_reason=$2 WHERE id=$1`, runID, truncate(err.Error(), 300))
		h.audit.Log(r.Context(), audit.Event{UserID: ptr(adminID.String()), Action: "admin.payin.init_failed", Resource: "admin_payin_run", ResourceID: runID.String(), IPAddress: r.RemoteAddr, RequestID: httpx.RequestIDFromContext(r.Context())})
		httpx.Error(w, r, 502, "provider_error", "Payment provider could not start the pay-in", nil)
		return
	}
	_, _ = h.pool.Exec(r.Context(), `UPDATE admin_payin_runs SET authorization_url=$2 WHERE id=$1`, runID, init.AuthorizationURL)
	h.audit.Log(r.Context(), audit.Event{UserID: ptr(adminID.String()), Action: "admin.payin.initiated", Resource: "admin_payin_run", ResourceID: runID.String(),
		Metadata: map[string]any{"target_user_id": userID, "amount_kobo": req.AmountKobo, "reference": reference}, IPAddress: r.RemoteAddr, RequestID: httpx.RequestIDFromContext(r.Context())})
	run, err := h.loadRun(r.Context(), `WHERE r.id=$1`, runID)
	if err != nil || run == nil {
		httpx.InternalError(w, r, fmt.Errorf("reload run: %v", err))
		return
	}
	httpx.JSON(w, http.StatusCreated, run)
}

func (h *Handler) loadRun(ctx context.Context, where string, args ...any) (map[string]any, error) {
	rows, err := queryMaps(ctx, h.pool, `SELECT r.id,r.admin_id,r.user_id,u.email AS user_email,r.provider_reference,r.amount_kobo,r.currency,r.status,r.authorization_url,
		r.failure_reason,r.confirmed_at,r.created_at,r.salary_payin_id,r.split_run_id,sr.status AS split_status
		FROM admin_payin_runs r JOIN users u ON u.id=r.user_id LEFT JOIN split_runs sr ON sr.id=r.split_run_id `+where+` LIMIT 1`, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (h *Handler) ListPayins(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	items, err := queryMaps(r.Context(), h.pool, `SELECT r.id,r.admin_id,r.user_id,u.email AS user_email,r.provider_reference,r.amount_kobo,r.currency,r.status,r.failure_reason,r.confirmed_at,r.created_at,r.split_run_id,sr.status AS split_status
		FROM admin_payin_runs r JOIN users u ON u.id=r.user_id LEFT JOIN split_runs sr ON sr.id=r.split_run_id ORDER BY r.created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, 200, map[string]any{"items": items, "limit": limit, "offset": offset})
}

// GetPayin returns one run with the per-rule split breakdown (requested vs allocated, skip reasons, remainder).
func (h *Handler) GetPayin(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, 400, "invalid_id", "Invalid run id", nil)
		return
	}
	run, err := h.loadRun(r.Context(), `WHERE r.id=$1`, id)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if run == nil {
		httpx.Error(w, r, 404, "not_found", "Pay-in run not found", nil)
		return
	}
	if splitID, ok := run["split_run_id"]; ok && splitID != nil {
		items, e := queryMaps(r.Context(), h.pool, `SELECT * FROM split_run_items WHERE split_run_id=$1 ORDER BY created_at`, splitID)
		if e != nil {
			httpx.InternalError(w, r, e)
			return
		}
		run["split_items"] = items
	}
	httpx.JSON(w, 200, run)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func ptr(s string) *string { return &s }
