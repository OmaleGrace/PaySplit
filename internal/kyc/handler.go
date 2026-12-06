package kyc

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// writeError maps service errors to responses without leaking provider internals.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var in *InputError
	switch {
	case errors.As(err, &in):
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", in.Msg, nil)
	case errors.Is(err, ErrProviderNotConfigured):
		httpx.Error(w, r, http.StatusServiceUnavailable, "kyc_provider_not_configured", "Identity verification is not available right now.", nil)
	case errors.Is(err, ErrProviderCredentials):
		httpx.Error(w, r, http.StatusServiceUnavailable, "kyc_provider_unavailable", "Identity verification is temporarily unavailable. Please try again later.", nil)
	case errors.Is(err, ErrProviderUnavailable):
		httpx.Error(w, r, http.StatusBadGateway, "kyc_provider_unavailable", "The identity provider is unavailable. Please try again shortly.", nil)
	case errors.Is(err, ErrProviderRejected):
		httpx.Error(w, r, http.StatusBadGateway, "kyc_provider_error", "The identity provider could not process the request.", nil)
	case errors.Is(err, ErrSessionNotFound):
		httpx.Error(w, r, http.StatusNotFound, "not_found", "Verification session not found", nil)
	default:
		httpx.InternalError(w, r, err)
	}
}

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
		if rec == nil {
			writeError(w, r, err)
			return
		}
		// The attempt was recorded: return it together with the error so clients can show the reason.
		status := http.StatusBadRequest
		code := "kyc_verification_failed"
		switch {
		case errors.Is(err, ErrProviderNotConfigured), errors.Is(err, ErrProviderCredentials):
			status, code = http.StatusServiceUnavailable, "kyc_provider_unavailable"
		case errors.Is(err, ErrProviderUnavailable), errors.Is(err, ErrProviderRejected):
			status, code = http.StatusBadGateway, "kyc_provider_unavailable"
		}
		httpx.JSON(w, status, map[string]any{"record": rec, "error": map[string]any{"code": code, "message": rec.FailureReason}})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"record": rec})
}

// StartSession starts (or resumes) the user's hosted Bytid verification.
func (h *Handler) StartSession(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req StartSessionRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_json", "Invalid request body", nil)
		return
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytesReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_json", "Invalid JSON request body", nil)
			return
		}
	}
	sess, created, err := h.svc.StartSession(r.Context(), userID, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.JSON(w, status, map[string]any{"session": sess})
}

// GetSession returns one of the caller's sessions (404 for anyone else's).
func (h *Handler) GetSession(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "not_found", "Verification session not found", nil)
		return
	}
	sess, err := h.svc.GetSession(r.Context(), userID, id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"session": sess})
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

// ---------------------------------------------------------------------------
// Bytid webhook
// ---------------------------------------------------------------------------

// WebhookHandler receives Bytid events. It is public, so the only thing that makes a request
// believable is a valid signature; and even then the outcome is re-read from Bytid's API.
type WebhookHandler struct {
	svc    *Service
	secret string
}

func NewWebhookHandler(svc *Service, secret string) *WebhookHandler {
	return &WebhookHandler{svc: svc, secret: secret}
}

func (h *WebhookHandler) HandleBytid(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if h.secret == "" {
		slog.Error("bytid webhook received but BYTID_WEBHOOK_SECRET is not set; rejecting")
		http.Error(w, "webhook not configured", http.StatusServiceUnavailable)
		return
	}
	if err := VerifyBytidSignature(h.secret, raw, r.Header.Get("Bytid-Signature"), timeNow()); err != nil {
		slog.Warn("bytid webhook rejected", "reason", err.Error(), "request_id", httpx.RequestIDFromContext(r.Context()))
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	var evt WebhookEvent
	if err := json.Unmarshal(raw, &evt); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if evt.ID == "" {
		evt.ID = r.Header.Get("Bytid-Event-Id")
	}
	if evt.Type == "" {
		evt.Type = r.Header.Get("Bytid-Event")
	}
	if evt.ID == "" || evt.Type == "" {
		http.Error(w, "missing event id or type", http.StatusBadRequest)
		return
	}
	hdr := map[string]string{"bytid-event": r.Header.Get("Bytid-Event"), "bytid-event-id": r.Header.Get("Bytid-Event-Id")}

	// Bytid wants a reply within 10 seconds; stay inside that.
	ctx, cancel := contextWithTimeout(r.Context(), webhookBudget)
	defer cancel()
	result, err := h.svc.ProcessWebhook(ctx, evt, raw, hdr)
	if err != nil {
		slog.Error("bytid webhook processing failed", "event", evt.ID, "type", evt.Type, "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "processing_failed", "Event could not be processed; it will be retried", nil)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"status": result})
}
