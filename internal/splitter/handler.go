package splitter

import (
	"context"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type KYCChecker interface {
	IsVerified(ctx context.Context, userID uuid.UUID) (bool, int, error)
}

type Handler struct {
	svc    *Service
	runner *Runner
	kyc    KYCChecker
}

func NewHandler(svc *Service, runner *Runner, kycChecker KYCChecker) *Handler {
	return &Handler{svc: svc, runner: runner, kyc: kycChecker}
}

func (h *Handler) CreateRule(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req CreateRuleRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	rule, err := h.svc.CreateRule(r.Context(), userID, req)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusCreated, rule)
}

func (h *Handler) ListRules(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	items, err := h.svc.ListRules(r.Context(), userID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) UpdateRule(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid rule id", nil)
		return
	}
	var req UpdateRuleRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	rule, err := h.svc.UpdateRule(r.Context(), userID, id, req)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Split rule not found", nil)
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, rule)
}

func (h *Handler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid rule id", nil)
		return
	}
	if err := h.svc.DeleteRule(r.Context(), userID, id); err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Split rule not found", nil)
			return
		}
		httpx.InternalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req PreviewRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	resp, err := h.svc.Preview(r.Context(), userID, req.AmountKobo)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type ExecuteRequest struct {
	AmountKobo       int64  `json:"amount_kobo"`
	Currency         string `json:"currency"`
	TriggerReference string `json:"trigger_reference"`
	IdempotencyKey   string `json:"idempotency_key"`
}

func (h *Handler) Execute(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	if h.kyc != nil {
		rules, err := h.svc.ListRules(r.Context(), userID)
		if err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		needsKYC := false
		for _, rule := range rules {
			if rule.IsActive && rule.DestinationType == DestBeneficiary {
				needsKYC = true
				break
			}
		}
		if needsKYC {
			verified, tier, err := h.kyc.IsVerified(r.Context(), userID)
			if err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			if !verified {
				httpx.Error(w, r, http.StatusForbidden, "kyc_required", "KYC verification is required before beneficiary disbursements", map[string]any{"tier": tier})
				return
			}
		}
	}
	var req ExecuteRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}
	if req.IdempotencyKey == "" {
		httpx.Error(w, r, http.StatusBadRequest, "idempotency_key_required", "Provide an idempotency_key in the body or Idempotency-Key header", nil)
		return
	}
	run, err := h.runner.ExecuteManual(r.Context(), userID, req.AmountKobo, req.Currency, req.TriggerReference, req.IdempotencyKey)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "execution_failed", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, run)
}

func (h *Handler) ListRuns(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, err := h.svc.repo.ListRuns(r.Context(), userID, limit, offset)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
}

func (h *Handler) GetRun(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid split run id", nil)
		return
	}
	run, err := h.svc.repo.GetRun(r.Context(), userID, id)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if run == nil {
		httpx.Error(w, r, http.StatusNotFound, "not_found", "Split run not found", nil)
		return
	}
	items, err := h.runner.ListRunItems(r.Context(), run.ID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"run": run, "items": items})
}
