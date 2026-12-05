package kyc

import (
	"net/http"

	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req VerifyRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	rec, err := h.svc.Verify(r.Context(), userID, req)
	if err != nil {
		// If record exists but verification failed, return 200 with record + error code? better 400/502 with details.
		status := http.StatusBadRequest
		if rec != nil && rec.Status == StatusFailed {
			status = http.StatusBadGateway
		}
		if rec != nil {
			httpx.JSON(w, status, map[string]any{"record": rec, "error": map[string]any{"code": "kyc_verification_failed", "message": err.Error()}})
			return
		}
		httpx.Error(w, r, status, "kyc_verification_failed", err.Error(), nil)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	st, err := h.svc.GetStatus(r.Context(), userID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, st)
}

func (h *Handler) History(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	events, err := h.svc.ListEvents(r.Context(), userID)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": events})
}
