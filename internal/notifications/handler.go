package notifications

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

type Handler struct{ pool *pgxpool.Pool }

func NewHandler(p *pgxpool.Pool) *Handler { return &Handler{pool: p} }
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	rows, err := h.pool.Query(r.Context(), `SELECT id,channel,type,title,body,data,status,read_at,created_at FROM notifications WHERE user_id=$1 AND channel='in_app' ORDER BY created_at DESC LIMIT $2`, uid, limit)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID        uuid.UUID       `json:"id"`
		Channel   string          `json:"channel"`
		Type      string          `json:"type"`
		Title     string          `json:"title"`
		Body      string          `json:"body"`
		Data      json.RawMessage `json:"data,omitempty"`
		Status    string          `json:"status"`
		ReadAt    any             `json:"read_at"`
		CreatedAt any             `json:"created_at"`
	}
	items := []item{}
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.ID, &x.Channel, &x.Type, &x.Title, &x.Body, &x.Data, &x.Status, &x.ReadAt, &x.CreatedAt); err != nil {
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
func (h *Handler) MarkRead(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, 400, "invalid_id", "Invalid notification id", nil)
		return
	}
	tag, err := h.pool.Exec(r.Context(), `UPDATE notifications SET read_at=COALESCE(read_at,NOW()) WHERE id=$1 AND user_id=$2 AND channel='in_app'`, id, uid)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.Error(w, r, 404, "not_found", "Notification not found", nil)
		return
	}
	httpx.JSON(w, 200, map[string]any{"id": id, "read": true})
}
func (h *Handler) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserIDFromContext(r.Context())
	tag, err := h.pool.Exec(r.Context(), `UPDATE notifications SET read_at=NOW() WHERE user_id=$1 AND channel='in_app' AND read_at IS NULL`, uid)
	if err != nil {
		httpx.InternalError(w, r, err)
		return
	}
	httpx.JSON(w, 200, map[string]any{"updated": tag.RowsAffected()})
}
