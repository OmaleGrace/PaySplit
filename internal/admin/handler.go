package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/audit"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/payments"
)

type Handler struct {
	pool        *pgxpool.Pool
	paystack    *payments.PaystackClient
	audit       *audit.Logger
	callbackURL string
}

func NewHandler(pool *pgxpool.Pool, paystack *payments.PaystackClient, auditLogger *audit.Logger, callbackURL string) *Handler {
	return &Handler{pool: pool, paystack: paystack, audit: auditLogger, callbackURL: callbackURL}
}

// RequireAdmin checks the database role on every request so revocation takes effect immediately.
func RequireAdmin(pool *pgxpool.Pool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, ok := auth.UserIDFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
				return
			}
			var allowed bool
			if err := pool.QueryRow(r.Context(), `SELECT is_admin AND is_active FROM users WHERE id=$1`, uid).Scan(&allowed); err != nil || !allowed {
				httpx.Error(w, r, http.StatusForbidden, "admin_required", "Administrator access required", nil)
				return
			}
			// Record admin API access for auditability; never include request bodies or secrets.
			meta, _ := json.Marshal(map[string]string{"method": r.Method, "path": r.URL.Path})
			_, auditErr := pool.Exec(r.Context(), `INSERT INTO audit_logs(user_id,action,resource_type,metadata,ip_address,request_id) VALUES($1,$2,'admin_api',$3::jsonb,$4,$5)`, uid, "admin."+strings.ToLower(r.Method), string(meta), r.RemoteAddr, httpx.RequestIDFromContext(r.Context()))
			if auditErr != nil {
				httpx.InternalError(w, r, auditErr)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (h *Handler) Overview(w http.ResponseWriter, r *http.Request) {
	var total, verified, unverified int64
	var confirmedSalaryKobo int64
	err := h.pool.QueryRow(r.Context(), `SELECT COUNT(*), COUNT(*) FILTER (WHERE EXISTS (SELECT 1 FROM kyc_records k WHERE k.user_id=u.id AND k.status='verified')), COUNT(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM kyc_records k WHERE k.user_id=u.id AND k.status='verified')) FROM users u`).Scan(&total, &verified, &unverified)
	if err == nil {
		err = h.pool.QueryRow(r.Context(), `SELECT COALESCE(SUM(amount_kobo),0) FROM salary_payins WHERE status='confirmed'`).Scan(&confirmedSalaryKobo)
	}
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"total_users": total, "verified_users": verified, "unverified_users": unverified, "confirmed_salary_paid_kobo": confirmedSalaryKobo, "currency": "NGN"})
}

func (h *Handler) Users(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	rows, err := h.pool.Query(r.Context(), `SELECT u.id,u.email,u.full_name,COALESCE(u.phone,''),u.email_verified_at,u.created_at,u.is_active,
 EXISTS(SELECT 1 FROM kyc_records k WHERE k.user_id=u.id AND k.status='verified'),
 EXISTS(SELECT 1 FROM salary_accounts s WHERE s.user_id=u.id AND s.status='active')
 FROM users u WHERE ($1='' OR u.email ILIKE '%'||$1||'%' OR u.full_name ILIKE '%'||$1||'%')
 ORDER BY u.created_at DESC LIMIT $2 OFFSET $3`, q, limit, offset)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID                  uuid.UUID `json:"id"`
		Email               string    `json:"email"`
		FullName            string    `json:"full_name"`
		Phone               string    `json:"phone,omitempty"`
		EmailVerifiedAt     any       `json:"email_verified_at"`
		CreatedAt           any       `json:"created_at"`
		Active              bool      `json:"active"`
		KYCVerified         bool      `json:"kyc_verified"`
		SalaryAccountActive bool      `json:"salary_account_active"`
	}
	items := []item{}
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.ID, &x.Email, &x.FullName, &x.Phone, &x.EmailVerifiedAt, &x.CreatedAt, &x.Active, &x.KYCVerified, &x.SalaryAccountActive); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		items = append(items, x)
	}
	if rows.Err() != nil {
		httpx.InternalError(w, r, rows.Err())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
}

func (h *Handler) UserDetail(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, 400, "invalid_id", "Invalid user id", nil)
		return
	}
	var u map[string]any = map[string]any{}
	var email, name, phone, country string
	var active, verified bool
	var created any
	err = h.pool.QueryRow(r.Context(), `SELECT email,full_name,COALESCE(phone,''),country_code,is_active,created_at,EXISTS(SELECT 1 FROM kyc_records WHERE user_id=$1 AND status='verified') FROM users WHERE id=$1`, id).Scan(&email, &name, &phone, &country, &active, &created, &verified)
	if err != nil {
		httpx.Error(w, r, 404, "not_found", "User not found", nil)
		return
	}
	u["id"] = id
	u["email"] = email
	u["full_name"] = name
	u["phone"] = phone
	u["country_code"] = country
	u["active"] = active
	u["created_at"] = created
	u["kyc_verified"] = verified
	var payday *int
	if err := h.pool.QueryRow(r.Context(), `SELECT expected_payday FROM users WHERE id=$1`, id).Scan(&payday); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	u["expected_payday"] = payday
	var salary map[string]any = map[string]any{"status": "not_provisioned"}
	var bank, account, accountName, status string
	err = h.pool.QueryRow(r.Context(), `SELECT bank_name,account_number,account_name,status FROM salary_accounts WHERE user_id=$1`, id).Scan(&bank, &account, &accountName, &status)
	if err == nil {
		if len(account) > 4 {
			account = "••••" + account[len(account)-4:]
		} else {
			account = "••••"
		}
		salary = map[string]any{"bank_name": bank, "account_number_masked": account, "account_name": accountName, "status": status}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		httpx.InternalError(w, r, err)
		return
	} else {
		var provisioningStatus string
		if e := h.pool.QueryRow(r.Context(), `SELECT status FROM salary_account_provisioning WHERE user_id=$1`, id).Scan(&provisioningStatus); e == nil {
			salary["status"] = provisioningStatus
		}
	}
	u["salary_account"] = salary
	for key, query := range map[string]string{
		"wallets":             `SELECT id,name,type,currency,status,created_at FROM wallets WHERE user_id=$1 ORDER BY created_at`,
		"beneficiaries":       `SELECT id,name,COALESCE(relationship,''),bank_name,RIGHT(account_number,4) AS account_number_last4,account_name,is_active,created_at FROM beneficiaries WHERE user_id=$1 ORDER BY created_at DESC`,
		"split_rules":         `SELECT id,name,rule_type,destination_type,priority,is_active,percent_bps,fixed_amount_kobo,pay_cycle_frequency,minimum_balance_kobo,created_at FROM split_rules WHERE user_id=$1 ORDER BY priority,created_at`,
		"salary_payins":       `SELECT id,provider_reference,amount_kobo,currency,status,confirmed_at,created_at FROM salary_payins WHERE user_id=$1 ORDER BY created_at DESC LIMIT 20`,
		"recent_transactions": `SELECT DISTINCT t.id,t.reference,t.kind,t.status,t.currency,t.total_amount_kobo,t.created_at FROM ledger_transactions t JOIN ledger_entries e ON e.ledger_transaction_id=t.id JOIN ledger_accounts a ON a.id=e.account_id WHERE a.user_id=$1 ORDER BY t.created_at DESC LIMIT 20`,
	} {
		items, e := queryMaps(r.Context(), h.pool, query, id)
		if e != nil {
			httpx.InternalError(w, r, e)
			return
		}
		u[key] = items
	}
	httpx.JSON(w, 200, u)
}

func (h *Handler) SalaryHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	rows, err := h.pool.Query(r.Context(), `SELECT id,user_id,provider_reference,amount_kobo,currency,status,confirmed_at,created_at FROM salary_payins ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID          uuid.UUID `json:"id"`
		UserID      uuid.UUID `json:"user_id"`
		Reference   string    `json:"provider_reference"`
		Amount      int64     `json:"amount_kobo"`
		Currency    string    `json:"currency"`
		Status      string    `json:"status"`
		ConfirmedAt any       `json:"confirmed_at"`
		CreatedAt   any       `json:"created_at"`
	}
	items := []item{}
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.ID, &x.UserID, &x.Reference, &x.Amount, &x.Currency, &x.Status, &x.ConfirmedAt, &x.CreatedAt); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		items = append(items, x)
	}
	if rows.Err() != nil {
		httpx.InternalError(w, r, rows.Err())
		return
	}
	httpx.JSON(w, 200, map[string]any{"items": items})
}

func queryMaps(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]map[string]any, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fields := rows.FieldDescriptions()
	out := []map[string]any{}
	for rows.Next() {
		// rows.Values() decodes enum/unknown OIDs as text, which Scan(&any) cannot.
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		item := map[string]any{}
		for i, f := range fields {
			v := values[i]
			switch t := v.(type) {
			case []byte:
				v = string(t)
			case [16]byte: // pgx returns uuid columns as raw bytes; emit canonical strings
				v = uuid.UUID(t).String()
			}
			item[string(f.Name)] = v
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
