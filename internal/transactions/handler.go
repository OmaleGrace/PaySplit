package transactions

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/money"
)

type Handler struct{ pool *pgxpool.Pool }

func NewHandler(pool *pgxpool.Pool) *Handler { return &Handler{pool: pool} }

type Transaction struct {
	ID              uuid.UUID `json:"id"`
	Reference       string    `json:"reference"`
	Kind            string    `json:"kind"`
	Description     string    `json:"description,omitempty"`
	Status          string    `json:"status"`
	Currency        string    `json:"currency"`
	TotalAmountKobo int64     `json:"total_amount_kobo"`
	AmountFormatted string    `json:"amount_formatted"`
	SourceProvider  string    `json:"source_provider,omitempty"`
	SourceReference string    `json:"source_reference,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	from, to, err := parseDateFilters(r)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}

	q := `
		SELECT DISTINCT t.id, t.reference, t.kind, COALESCE(t.description,''), t.status, t.currency, t.total_amount_kobo,
		       COALESCE(t.source_provider,''), COALESCE(t.source_reference,''), t.created_at, t.updated_at
		FROM ledger_transactions t
		JOIN ledger_entries e ON e.ledger_transaction_id = t.id
		JOIN ledger_accounts a ON a.id = e.account_id
		WHERE a.user_id = $1`
	args := []any{userID}
	n := 2
	if from != nil {
		q += fmt.Sprintf(" AND t.created_at >= $%d", n)
		args = append(args, *from)
		n++
	}
	if to != nil {
		q += fmt.Sprintf(" AND t.created_at <= $%d", n)
		args = append(args, *to)
		n++
	}
	q += fmt.Sprintf(" ORDER BY t.created_at DESC LIMIT $%d OFFSET $%d", n, n+1)
	args = append(args, limit, offset)

	rows, err := h.pool.Query(r.Context(), q, args...)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	var items []Transaction
	for rows.Next() {
		var t Transaction
		if err := rows.Scan(&t.ID, &t.Reference, &t.Kind, &t.Description, &t.Status, &t.Currency, &t.TotalAmountKobo, &t.SourceProvider, &t.SourceReference, &t.CreatedAt, &t.UpdatedAt); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		t.AmountFormatted = money.FormatNGN(money.Kobo(t.TotalAmountKobo))
		items = append(items, t)
	}
	if err := rows.Err(); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid transaction id", nil)
		return
	}

	var t Transaction
	err = h.pool.QueryRow(r.Context(), `
		SELECT DISTINCT t.id, t.reference, t.kind, COALESCE(t.description,''), t.status, t.currency, t.total_amount_kobo,
		       COALESCE(t.source_provider,''), COALESCE(t.source_reference,''), t.created_at, t.updated_at
		FROM ledger_transactions t
		JOIN ledger_entries e ON e.ledger_transaction_id = t.id
		JOIN ledger_accounts a ON a.id = e.account_id
		WHERE t.id=$1 AND a.user_id=$2
	`, id, userID).Scan(&t.ID, &t.Reference, &t.Kind, &t.Description, &t.Status, &t.Currency, &t.TotalAmountKobo, &t.SourceProvider, &t.SourceReference, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		// no rows
		httpx.Error(w, r, http.StatusNotFound, "not_found", "Transaction not found", nil)
		return
	}
	t.AmountFormatted = money.FormatNGN(money.Kobo(t.TotalAmountKobo))

	// include entries
	rows, err := h.pool.Query(r.Context(), `
		SELECT e.id, e.account_id, e.direction, e.amount_kobo, e.created_at, a.name, a.account_type
		FROM ledger_entries e JOIN ledger_accounts a ON a.id=e.account_id
		WHERE e.ledger_transaction_id=$1 ORDER BY e.created_at ASC
	`, id)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	type Entry struct {
		ID          string    `json:"id"`
		AccountID   string    `json:"account_id"`
		AccountName string    `json:"account_name"`
		AccountType string    `json:"account_type"`
		Direction   string    `json:"direction"`
		AmountKobo  int64     `json:"amount_kobo"`
		CreatedAt   time.Time `json:"created_at"`
	}
	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.AccountID, &e.Direction, &e.AmountKobo, &e.CreatedAt, &e.AccountName, &e.AccountType); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		entries = append(entries, e)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"transaction": t, "entries": entries})
}

func (h *Handler) Receipt(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid transaction id", nil)
		return
	}

	var t Transaction
	err = h.pool.QueryRow(r.Context(), `
		SELECT DISTINCT t.id, t.reference, t.kind, COALESCE(t.description,''), t.status, t.currency, t.total_amount_kobo,
		       COALESCE(t.source_provider,''), COALESCE(t.source_reference,''), t.created_at, t.updated_at
		FROM ledger_transactions t
		JOIN ledger_entries e ON e.ledger_transaction_id = t.id
		JOIN ledger_accounts a ON a.id = e.account_id
		WHERE t.id=$1 AND a.user_id=$2
	`, id, userID).Scan(&t.ID, &t.Reference, &t.Kind, &t.Description, &t.Status, &t.Currency, &t.TotalAmountKobo, &t.SourceProvider, &t.SourceReference, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "not_found", "Transaction not found", nil)
		return
	}

	receipt := map[string]any{
		"receipt_number":   "RCPT-" + strings.ToUpper(t.Reference),
		"transaction_id":   t.ID,
		"reference":        t.Reference,
		"kind":             t.Kind,
		"description":      t.Description,
		"status":           t.Status,
		"amount_kobo":      t.TotalAmountKobo,
		"amount_formatted": money.FormatNGN(money.Kobo(t.TotalAmountKobo)),
		"currency":         t.Currency,
		"source_provider":  t.SourceProvider,
		"source_reference": t.SourceReference,
		"created_at":       t.CreatedAt,
		"issued_at":        time.Now().UTC(),
	}
	httpx.JSON(w, http.StatusOK, receipt)
}

func (h *Handler) StatementCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	from, to, err := parseDateFilters(r)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}

	q := `
		SELECT DISTINCT t.created_at, t.reference, t.kind, COALESCE(t.description,''), t.status, t.currency, t.total_amount_kobo
		FROM ledger_transactions t
		JOIN ledger_entries e ON e.ledger_transaction_id = t.id
		JOIN ledger_accounts a ON a.id = e.account_id
		WHERE a.user_id = $1`
	args := []any{userID}
	n := 2
	if from != nil {
		q += fmt.Sprintf(" AND t.created_at >= $%d", n)
		args = append(args, *from)
		n++
	}
	if to != nil {
		q += fmt.Sprintf(" AND t.created_at <= $%d", n)
		args = append(args, *to)
		n++
	}
	q += " ORDER BY t.created_at DESC"

	rows, err := h.pool.Query(r.Context(), q, args...)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", "attachment; filename=statement.csv")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"date", "reference", "kind", "description", "status", "currency", "amount_kobo", "amount_formatted"})
	for rows.Next() {
		var createdAt time.Time
		var reference, kind, desc, status, currency string
		var amount int64
		if err := rows.Scan(&createdAt, &reference, &kind, &desc, &status, &currency, &amount); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		_ = cw.Write([]string{createdAt.Format(time.RFC3339), reference, kind, desc, status, currency, fmt.Sprintf("%d", amount), money.FormatNGN(money.Kobo(amount))})
	}
	cw.Flush()
}

func parseDateFilters(r *http.Request) (*time.Time, *time.Time, error) {
	var fromPtr, toPtr *time.Time
	if v := strings.TrimSpace(r.URL.Query().Get("from")); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid from date, expected RFC3339")
		}
		fromPtr = &t
	}
	if v := strings.TrimSpace(r.URL.Query().Get("to")); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid to date, expected RFC3339")
		}
		toPtr = &t
	}
	return fromPtr, toPtr, nil
}

// StatementPDF exports the user's ledger transactions as a portable PDF statement.
func (h *Handler) StatementPDF(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	from, to, err := parseDateFilters(r)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	q := `SELECT DISTINCT t.created_at,t.reference,t.kind,COALESCE(t.description,''),t.status,t.currency,t.total_amount_kobo
	FROM ledger_transactions t JOIN ledger_entries e ON e.ledger_transaction_id=t.id JOIN ledger_accounts a ON a.id=e.account_id WHERE a.user_id=$1`
	args := []any{userID}
	n := 2
	if from != nil {
		q += fmt.Sprintf(" AND t.created_at >= $%d", n)
		args = append(args, *from)
		n++
	}
	if to != nil {
		q += fmt.Sprintf(" AND t.created_at <= $%d", n)
		args = append(args, *to)
		n++
	}
	q += ` ORDER BY t.created_at DESC LIMIT 5000`
	rows, err := h.pool.Query(r.Context(), q, args...)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	lines := []string{"PaySplit - Account Statement", "Generated: " + time.Now().UTC().Format(time.RFC3339)}
	if from != nil {
		lines = append(lines, "From: "+from.Format(time.RFC3339))
	}
	if to != nil {
		lines = append(lines, "To: "+to.Format(time.RFC3339))
	}
	lines = append(lines, "", "DATE | REFERENCE | TYPE | STATUS | AMOUNT (NGN)", strings.Repeat("-", 95))
	for rows.Next() {
		var created time.Time
		var reference, kind, description, status, currency string
		var amount int64
		if err := rows.Scan(&created, &reference, &kind, &description, &status, &currency, &amount); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		if len(description) > 36 {
			description = description[:36]
		}
		amountMajor := float64(amount) / 100
		lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %s %.2f", created.UTC().Format("2006-01-02 15:04"), reference, kind, status, currency, amountMajor))
		if description != "" {
			lines = append(lines, "  "+description)
		}
	}
	if err := rows.Err(); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	pdf := buildStatementPDF(lines)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "attachment; filename=paysplit-statement.pdf")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(pdf)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdf)
}
