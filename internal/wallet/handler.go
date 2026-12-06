package wallet

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct {
	svc  *Service
	repo *Repository
}

func NewHandler(svc *Service, repo *Repository) *Handler { return &Handler{svc: svc, repo: repo} }

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req CreateWalletRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	wallet, err := h.svc.Create(r.Context(), userID, req)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusCreated, wallet)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	wallets, err := h.svc.List(r.Context(), userID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": wallets})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid wallet id", nil)
		return
	}
	wallet, err := h.svc.Get(r.Context(), userID, id)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Wallet not found", nil)
			return
		}
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, wallet)
}

func (h *Handler) Transactions(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid wallet id", nil)
		return
	}
	wallet, err := h.svc.Get(r.Context(), userID, id)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Wallet not found", nil)
			return
		}
		httpx.InternalError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	var fromPtr, toPtr *time.Time
	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err == nil {
			fromPtr = &t
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err == nil {
			toPtr = &t
		}
	}
	items, err := h.repo.ListStatement(r.Context(), wallet.LedgerAccountID, limit, offset, fromPtr, toPtr)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"wallet_id": wallet.ID, "items": items, "limit": limit, "offset": offset})
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_id", "Invalid wallet id", nil)
		return
	}
	var req UpdateWalletRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	updated, err := h.svc.Update(r.Context(), userID, id, req)
	if err != nil {
		if err == ErrNotFound {
			httpx.Error(w, r, http.StatusNotFound, "not_found", "Wallet not found", nil)
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, updated)
}
