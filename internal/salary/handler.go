package salary

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/payments"
)

type Handler struct {
	pool          *pgxpool.Pool
	paystack      *payments.PaystackClient
	preferredBank string
	simulate      bool
}

// WithSimulatedFallback enables the labelled sandbox fallback (only ever wired with an sk_test_ key).
func (h *Handler) WithSimulatedFallback(on bool) *Handler { h.simulate = on; return h }

func NewHandler(p *pgxpool.Pool, paystack *payments.PaystackClient, preferredBank string) *Handler {
	return &Handler{pool: p, paystack: paystack, preferredBank: preferredBank}
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	var payday *int
	if err := h.pool.QueryRow(r.Context(), `SELECT expected_payday FROM users WHERE id=$1`, uid).Scan(&payday); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	var id, provider, accountName, accountNumber, bankName, currency, status string
	err := h.pool.QueryRow(r.Context(), `SELECT id::text,provider,account_name,account_number,bank_name,currency,status FROM salary_accounts WHERE user_id=$1`, uid).Scan(&id, &provider, &accountName, &accountNumber, &bankName, &currency, &status)
	account := map[string]any{"status": "not_provisioned"}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.InternalError(w, r, err)
		return
	}
	if err == nil {
		masked := accountNumber
		if len(masked) > 4 {
			masked = "••••" + masked[len(masked)-4:]
		}
		account = map[string]any{"id": id, "provider": provider, "account_name": accountName, "account_number_masked": masked, "bank_name": bankName, "currency": currency, "status": status}
		if provider == SimulatedProvider {
			account["simulated"] = true
			account["notice"] = SimulatedNotice
		}
	} else {
		var provisioningStatus string
		if e := h.pool.QueryRow(r.Context(), `SELECT status FROM salary_account_provisioning WHERE user_id=$1`, uid).Scan(&provisioningStatus); e == nil {
			account["status"] = provisioningStatus
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"expected_payday": payday, "salary_account": account, "note": "Expected payday is informational only. A split is triggered only by a confirmed salary pay-in."})
}

type paydayRequest struct {
	ExpectedPayday *int `json:"expected_payday"`
}

func (h *Handler) UpdatePayday(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	var req paydayRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.ExpectedPayday != nil && (*req.ExpectedPayday < 1 || *req.ExpectedPayday > 31) {
		httpx.Error(w, r, 400, "validation_error", "expected_payday must be between 1 and 31", nil)
		return
	}
	_, err := h.pool.Exec(r.Context(), `UPDATE users SET expected_payday=$2,updated_at=$3 WHERE id=$1`, uid, req.ExpectedPayday, time.Now().UTC())
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, 200, map[string]any{"expected_payday": req.ExpectedPayday})
}

type provisionRequest struct {
	Consent bool `json:"consent"`
}

// Provision creates a Paystack customer and then requests a dedicated account.
// A persisted state machine prevents a timeout/restart from blindly creating a second DVA.
func (h *Handler) Provision(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	if h.paystack == nil || strings.TrimSpace(h.paystack.SecretKey) == "" {
		httpx.Error(w, r, http.StatusServiceUnavailable, "provider_not_configured", "Paystack is not configured", nil)
		return
	}
	var req provisionRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if !req.Consent {
		httpx.Error(w, r, 400, "consent_required", "Explicit consent is required before creating a salary account", nil)
		return
	}
	var email, fullName, phone string
	if err := h.pool.QueryRow(r.Context(), `SELECT email,full_name,COALESCE(phone,'') FROM users WHERE id=$1 AND is_active=true`, uid).Scan(&email, &fullName, &phone); err != nil {
		httpx.Error(w, r, 404, "user_not_found", "User not found", nil)
		return
	}
	if strings.TrimSpace(phone) == "" {
		httpx.Error(w, r, 400, "phone_required", "Add a phone number to your profile before provisioning a salary account", nil)
		return
	}
	parts := strings.Fields(fullName)
	if len(parts) < 2 {
		httpx.Error(w, r, 400, "name_required", "A first and last name are required for salary account provisioning", nil)
		return
	}
	var verified bool
	if err := h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM kyc_records WHERE user_id=$1 AND status='verified')`, uid).Scan(&verified); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if !verified {
		httpx.Error(w, r, http.StatusForbidden, "kyc_required", "Complete identity verification before requesting a salary account", nil)
		return
	}
	// Financial account provisioning is restricted to adults. If the verified
	// identity does not include a date of birth, fail closed rather than guess.
	var dob *time.Time
	if err := h.pool.QueryRow(r.Context(), `SELECT MAX(date_of_birth) FROM kyc_records WHERE user_id=$1 AND status='verified'`, uid).Scan(&dob); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if dob == nil {
		httpx.Error(w, r, http.StatusForbidden, "age_verification_required", "A verified date of birth is required before salary account provisioning", nil)
		return
	}
	now := time.Now().UTC()
	age := now.Year() - dob.Year()
	if now.Month() < dob.Month() || (now.Month() == dob.Month() && now.Day() < dob.Day()) {
		age--
	}
	if age < 18 {
		httpx.Error(w, r, http.StatusForbidden, "age_restricted", "Salary account provisioning is available only to adults", nil)
		return
	}
	var alreadyProvisioned bool
	if err := h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM salary_accounts WHERE user_id=$1 AND status='active')`, uid).Scan(&alreadyProvisioned); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if alreadyProvisioned {
		h.Get(w, r)
		return
	}

	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	_, err = tx.Exec(r.Context(), `INSERT INTO salary_account_provisioning(user_id,status,step,consent_at,consent_ip,consent_user_agent,consent_version) VALUES($1,'pending','requested',NOW(),$2,$3,'v1') ON CONFLICT(user_id) DO NOTHING`, uid, r.RemoteAddr, r.UserAgent())
	if err != nil {
		_ = tx.Rollback(r.Context())
		httpx.InternalError(w, r, err)
		return
	}
	var state, step, customerCode string
	shouldCallDVA := false
	err = tx.QueryRow(r.Context(), `SELECT status,step,COALESCE(provider_customer_code,'') FROM salary_account_provisioning WHERE user_id=$1 FOR UPDATE`, uid).Scan(&state, &step, &customerCode)
	if err != nil {
		_ = tx.Rollback(r.Context())
		httpx.InternalError(w, r, err)
		return
	}
	if state == "active" {
		_ = tx.Commit(r.Context())
		h.Get(w, r)
		return
	}
	if state == "failed" {
		_ = tx.Rollback(r.Context())
		var reason string
		_ = h.pool.QueryRow(r.Context(), `SELECT COALESCE(failure_reason,'') FROM salary_account_provisioning WHERE user_id=$1`, uid).Scan(&reason)
		if h.simulate && DVANotAvailable(reason) {
			if err := h.createSimulated(r.Context(), uid, fullName, reason); err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			h.Get(w, r)
			return
		}
		httpx.Error(w, r, http.StatusConflict, "provisioning_failed", "Salary account provisioning needs provider/support review; it will not be retried automatically", nil)
		return
	}
	if step == "customer_requested" || step == "dva_requested" {
		_ = tx.Rollback(r.Context())
		httpx.JSON(w, http.StatusAccepted, map[string]any{"status": "pending", "message": "A provider request is already in progress. It will not be submitted again automatically."})
		return
	}
	if step == "requested" {
		_, err = tx.Exec(r.Context(), `UPDATE salary_account_provisioning SET step='customer_requested' WHERE user_id=$1`, uid)
		if err != nil {
			_ = tx.Rollback(r.Context())
			httpx.InternalError(w, r, err)
			return
		}
		if err = tx.Commit(r.Context()); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		customer, providerErr := h.paystack.CreateCustomer(r.Context(), payments.CreateCustomerRequest{Email: email, FirstName: parts[0], LastName: parts[len(parts)-1], Phone: phone})
		if providerErr != nil {
			_, _ = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET status='failed',step='failed',failure_reason=$2 WHERE user_id=$1`, uid, providerErr.Error())
			httpx.Error(w, r, http.StatusBadGateway, "provider_error", "Could not create provider customer; provisioning requires review", nil)
			return
		}
		customerCode = customer.CustomerCode
		_, err = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET step='dva_requested',provider_customer_code=$2 WHERE user_id=$1 AND step='customer_requested'`, uid, customerCode)
		if err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		step = "dva_requested"
		shouldCallDVA = true
	} else if step == "customer_created" {
		// Claim the DVA request step while holding the row lock. Concurrent retries
		// will then observe dva_requested and return 202 instead of creating another account.
		_, err = tx.Exec(r.Context(), `UPDATE salary_account_provisioning SET step='dva_requested' WHERE user_id=$1 AND step='customer_created'`, uid)
		if err != nil {
			_ = tx.Rollback(r.Context())
			httpx.InternalError(w, r, err)
			return
		}
		if err = tx.Commit(r.Context()); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		shouldCallDVA = true
	} else {
		_ = tx.Commit(r.Context())
	}

	if shouldCallDVA {
		account, providerErr := h.paystack.CreateDedicatedAccount(r.Context(), payments.DedicatedAccountRequest{Customer: customerCode, PreferredBank: h.preferredBank})
		if providerErr != nil && h.simulate && DVANotAvailable(providerErr.Error()) {
			if err := h.createSimulated(r.Context(), uid, fullName, providerErr.Error()); err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			h.Get(w, r)
			return
		}
		if providerErr != nil {
			_, _ = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET status='failed',step='failed',failure_reason=$2 WHERE user_id=$1`, uid, providerErr.Error())
			httpx.Error(w, r, http.StatusBadGateway, "provider_error", "The provider did not confirm a dedicated salary account. Review the provider dashboard before retrying.", nil)
			return
		}
		currency := strings.ToUpper(account.Currency)
		if currency == "" {
			currency = "NGN"
		}
		bankName := account.Bank.Name
		if bankName == "" {
			bankName = h.preferredBank
		}
		_, err = h.pool.Exec(r.Context(), `INSERT INTO salary_accounts(user_id,provider,provider_customer_code,provider_account_id,account_name,account_number,bank_name,currency,status,provider_metadata,provisioned_at) VALUES($1,'paystack',$2,$3,$4,$5,$6,$7,'active',$8::jsonb,NOW()) ON CONFLICT(user_id) DO NOTHING`, uid, customerCode, strconv.FormatInt(account.ID, 10), account.AccountName, account.AccountNumber, bankName, currency, `{"assigned":true,"active":true}`)
		if err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		_, err = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET status='active',step='active',failure_reason=NULL WHERE user_id=$1`, uid)
		if err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		h.Get(w, r)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"status": "pending"})
}
