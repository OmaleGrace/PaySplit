package beneficiary

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) ListBanks(w http.ResponseWriter, r *http.Request) {
	banks, err := h.svc.ListBanks(r.Context())
	if err != nil {
		httpx.Error(w, r, http.StatusBadGateway, "provider_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": banks})
}

func (h *Handler) ResolveAccount(w http.ResponseWriter, r *http.Request) {
	var req ResolveAccountRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	resp, err := h.svc.ResolveAccount(r.Context(), req.BankCode, req.AccountNumber)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "resolve_failed", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req CreateRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	b, err := h.svc.Create(r.Context(), userID, req)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusCreated, b)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	items, err := h.svc.List(r.Context(), userID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid beneficiary id", nil)
		return
	}
	b, err := h.svc.Get(r.Context(), userID, id)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Beneficiary not found", nil)
			return
		}
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, b)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid beneficiary id", nil)
		return
	}
	var req UpdateRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	b, err := h.svc.Update(r.Context(), userID, id, req)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Beneficiary not found", nil)
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, b)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid beneficiary id", nil)
		return
	}
	if err := h.svc.Delete(r.Context(), userID, id); err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Beneficiary not found", nil)
			return
		}
		httpx.InternalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
