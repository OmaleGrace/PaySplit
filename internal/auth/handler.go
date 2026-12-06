package auth

import (
	"errors"
	"net/http"

	"github.com/recoding/paysplit/internal/audit"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct {
	svc   *Service
	audit *audit.Logger
}

func NewHandler(svc *Service, auditLogger *audit.Logger) *Handler {
	return &Handler{svc: svc, audit: auditLogger}
}

func (h *Handler) RegisterRoutes(r interface {
	Post(pattern string, h http.HandlerFunc)
	Get(pattern string, h http.HandlerFunc)
}) {
	// no-op helper; routes are mounted explicitly in main/router setup
	_ = r
}

func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var req RegisterRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	resp, err := h.svc.Register(r.Context(), req, r.UserAgent(), clientIP(r))
	if err != nil {
		h.writeAuthError(w, r, err)
		return
	}
	h.audit.Log(r.Context(), audit.Event{UserID: ptr(resp.User.ID.String()), Action: "auth.register", Resource: "user", ResourceID: resp.User.ID.String(), IPAddress: clientIP(r), RequestID: httpx.RequestIDFromContext(r.Context())})
	httpx.JSON(w, http.StatusCreated, resp)
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	resp, err := h.svc.Login(r.Context(), req, r.UserAgent(), clientIP(r))
	if err != nil {
		h.writeAuthError(w, r, err)
		return
	}
	h.audit.Log(r.Context(), audit.Event{UserID: ptr(resp.User.ID.String()), Action: "auth.login", Resource: "user", ResourceID: resp.User.ID.String(), IPAddress: clientIP(r), RequestID: httpx.RequestIDFromContext(r.Context())})
	httpx.JSON(w, http.StatusOK, resp)
}

func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	var req RefreshRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	resp, err := h.svc.Refresh(r.Context(), req.RefreshToken, r.UserAgent(), clientIP(r))
	if err != nil {
		h.writeAuthError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	var req RefreshRequest
	// allow empty body/logout without token; still return 200
	_ = httpx.DecodeJSON(w, r, &req)
	if req.RefreshToken != "" {
		_ = h.svc.Logout(r.Context(), req.RefreshToken)
	}
	if uid, ok := UserIDFromContext(r.Context()); ok {
		id := uid.String()
		h.audit.Log(r.Context(), audit.Event{UserID: &id, Action: "auth.logout", Resource: "user", ResourceID: id, IPAddress: clientIP(r), RequestID: httpx.RequestIDFromContext(r.Context())})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"message": "logged out"})
}

func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req ForgotPasswordRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if err := h.svc.ForgotPassword(r.Context(), req.Email); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"message": "If the email exists, a password reset link has been sent."})
}

func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req ResetPasswordRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if err := h.svc.ResetPassword(r.Context(), req.Token, req.NewPassword); err != nil {
		h.writeAuthError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"message": "Password reset successful"})
}

func (h *Handler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req VerifyEmailRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if err := h.svc.VerifyEmail(r.Context(), req.Token); err != nil {
		h.writeAuthError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"message": "Email verified successfully"})
}

func (h *Handler) ResendVerification(w http.ResponseWriter, r *http.Request) {
	uid, ok := UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	if err := h.svc.ResendVerification(r.Context(), uid); err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"message": "If your account is unverified, a verification email has been sent."})
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	uid, ok := UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	u, err := h.svc.repo.GetUserByID(r.Context(), uid)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if u == nil {
		httpx.Error(w, r, http.StatusNotFound, "not_found", "User not found", nil)
		return
	}
	httpx.JSON(w, http.StatusOK, sanitizeUser(*u))
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// ChangePassword lets any authenticated user (customer or admin) rotate their password.
// All refresh sessions are revoked, so clients must sign in again.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	uid, ok := UserIDFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
		return
	}
	var req changePasswordRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	switch err := h.svc.ChangePassword(r.Context(), uid, req.CurrentPassword, req.NewPassword); {
	case err == nil:
		h.audit.Log(r.Context(), audit.Event{UserID: ptr(uid.String()), Action: "auth.password_changed", Resource: "user", ResourceID: uid.String(), IPAddress: clientIP(r), RequestID: httpx.RequestIDFromContext(r.Context())})
		httpx.JSON(w, http.StatusOK, map[string]string{"message": "Password changed. Please sign in again."})
	case errors.Is(err, ErrWeakPassword):
		httpx.Error(w, r, http.StatusBadRequest, "validation_error", "Password must be 8-128 chars and include letters and numbers", nil)
	case errors.Is(err, ErrInvalidCredentials2):
		h.audit.Log(r.Context(), audit.Event{UserID: ptr(uid.String()), Action: "auth.password_change_failed", Resource: "user", ResourceID: uid.String(), IPAddress: clientIP(r), RequestID: httpx.RequestIDFromContext(r.Context())})
		httpx.Error(w, r, http.StatusUnauthorized, "invalid_credentials", "Current password is incorrect", nil)
	default:
		httpx.InternalError(w, r, err)
	}
}

func (h *Handler) writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrEmailAlreadyUsed):
		httpx.Error(w, r, http.StatusConflict, "email_already_used", "An account with this email already exists", nil)
	case errors.Is(err, ErrInvalidCredentials):
		httpx.Error(w, r, http.StatusUnauthorized, "invalid_credentials", "Invalid email or password", nil)
	case errors.Is(err, ErrUserInactive):
		httpx.Error(w, r, http.StatusForbidden, "account_inactive", "This account is inactive", nil)
	case errors.Is(err, ErrInvalidToken), errors.Is(err, ErrInvalidRefresh):
		httpx.Error(w, r, http.StatusUnauthorized, "invalid_token", "Invalid or expired token", nil)
	default:
		// Validation errors are returned as plain errors from service; expose message safely.
		if isValidationMessage(err.Error()) {
			httpx.Error(w, r, http.StatusBadRequest, "validation_error", err.Error(), nil)
			return
		}
		httpx.InternalError(w, r, err)
	}
}

func isValidationMessage(msg string) bool {
	switch {
	case msg == "invalid email",
		msg == "full_name must be between 2 and 100 characters",
		msg == "invalid phone number",
		msg == "password must be 8-128 chars and include letters and numbers",
		msg == "password must be at least 8 characters":
		return true
	default:
		return false
	}
}

func ptr(s string) *string { return &s }

func clientIP(r *http.Request) string { return httpx.ClientIP(r) }

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}
