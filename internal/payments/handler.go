package payments

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct {
	paystack *PaystackClient
}

func NewHandler(paystack *PaystackClient) *Handler { return &Handler{paystack: paystack} }

type InitializeRequest struct {
	AmountKobo  int64  `json:"amount_kobo"`
	Currency    string `json:"currency"`
	CallbackURL string `json:"callback_url"`
}

func (h *Handler) Initialize(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	email, _ := auth.EmailFromContext(r.Context())
	if email == "" {
		httpx.Error(w, r, http.StatusBadRequest, "missing_email", "Authenticated user email missing", nil)
		return
	}
	var req InitializeRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.AmountKobo <= 0 {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", "amount_kobo must be greater than zero", nil)
		return
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "NGN"
	}
	if currency != "NGN" {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", "only NGN is supported", nil)
		return
	}
	if h.paystack == nil || h.paystack.SecretKey == "" {
		httpx.Error(w, r, http.StatusBadGateway, "provider_not_configured", "Paystack is not configured. Set PAYSTACK_SECRET_KEY.", nil)
		return
	}
	ref := "ps_dep_" + uuid.New().String()
	resp, err := h.paystack.InitializeTransaction(r.Context(), InitializeTransactionRequest{
		Email:       email,
		Amount:      req.AmountKobo,
		Currency:    currency,
		Reference:   ref,
		CallbackURL: req.CallbackURL,
		Metadata: map[string]any{
			"user_id":    userID.String(),
			"purpose":    "wallet_deposit",
			"created_at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		httpx.Error(w, r, http.StatusBadGateway, "provider_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	reference := strings.TrimSpace(r.URL.Query().Get("reference"))
	if reference == "" {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", "reference is required", nil)
		return
	}
	if h.paystack == nil || h.paystack.SecretKey == "" {
		httpx.Error(w, r, http.StatusBadGateway, "provider_not_configured", "Paystack is not configured", nil)
		return
	}
	resp, err := h.paystack.VerifyTransaction(r.Context(), reference)
	if err != nil {
		httpx.Error(w, r, http.StatusBadGateway, "provider_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, resp)
}
