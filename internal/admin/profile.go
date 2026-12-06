package admin

import (
	"net/http"
	"strings"

	"github.com/recoding/paysplit/internal/audit"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

// Me returns the signed-in administrator's profile (FR-33).
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	rows, err := queryMaps(r.Context(), h.pool, `SELECT id,email,full_name,COALESCE(phone,'') AS phone,created_at FROM users WHERE id=$1`, uid)
	if err != nil || len(rows) == 0 {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, 200, rows[0])
}

type updateProfileRequest struct {
	FullName *string `json:"full_name"`
	Phone    *string `json:"phone"`
}

// UpdateMe edits name/phone. Every change is audited with the field names (never values) changed.
func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	var req updateProfileRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.FullName == nil && req.Phone == nil {
		httpx.Error(w, r, 400, "validation_error", "Provide full_name and/or phone", nil)
		return
	}
	changed := []string{}
	if req.FullName != nil {
		name := httpx.CleanString(*req.FullName, 100)
		if !httpx.ValidName(name) {
			httpx.Error(w, r, 400, "validation_error", "full_name must be between 2 and 100 characters", nil)
			return
		}
		if _, err := h.pool.Exec(r.Context(), `UPDATE users SET full_name=$2 WHERE id=$1`, uid, name); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		changed = append(changed, "full_name")
	}
	if req.Phone != nil {
		phone := strings.TrimSpace(*req.Phone)
		if !httpx.ValidPhone(phone) {
			httpx.Error(w, r, 400, "validation_error", "invalid phone number", nil)
			return
		}
		if _, err := h.pool.Exec(r.Context(), `UPDATE users SET phone=$2 WHERE id=$1`, uid, phone); err != nil {
			httpx.InternalError(w, r, err)
			return
		}
		changed = append(changed, "phone")
	}
	h.audit.Log(r.Context(), audit.Event{UserID: ptr(uid.String()), Action: "admin.profile_updated", Resource: "user", ResourceID: uid.String(), Metadata: map[string]any{"fields": changed}, IPAddress: r.RemoteAddr, RequestID: httpx.RequestIDFromContext(r.Context())})
	h.Me(w, r)
}
