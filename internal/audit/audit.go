package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Logger struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Logger {
	return &Logger{pool: pool}
}

type Event struct {
	UserID     *string
	Action     string
	Resource   string
	ResourceID string
	Metadata   interface{}
	IPAddress  string
	RequestID  string
}

func (l *Logger) Log(ctx context.Context, e Event) {
	if l == nil || l.pool == nil {
		return
	}
	var meta []byte
	if e.Metadata != nil {
		b, err := json.Marshal(e.Metadata)
		if err == nil {
			meta = b
		}
	}
	_, err := l.pool.Exec(ctx, `
		INSERT INTO audit_logs (user_id, action, resource_type, resource_id, metadata, ip_address, request_id)
		VALUES ($1, $2, $3, NULLIF($4,'')::uuid, $5, NULLIF($6,''), NULLIF($7,''))
	`, e.UserID, e.Action, e.Resource, e.ResourceID, meta, e.IPAddress, e.RequestID)
	if err != nil {
		slog.Error("audit log insert failed", "action", e.Action, "error", err)
	}
}
