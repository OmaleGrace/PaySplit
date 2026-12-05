package notify

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/email"
)

type Channel string
type Status string

const (
	ChannelEmail  Channel = "email"
	ChannelInApp  Channel = "in_app"
	StatusPending Status  = "pending"
	StatusSent    Status  = "sent"
	StatusFailed  Status  = "failed"
)

type Notification struct {
	ID        uuid.UUID       `json:"id"`
	UserID    uuid.UUID       `json:"user_id"`
	Channel   Channel         `json:"channel"`
	Type      string          `json:"type"`
	Title     string          `json:"title"`
	Body      string          `json:"body"`
	Data      json.RawMessage `json:"data,omitempty"`
	Status    Status          `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
	SentAt    *time.Time      `json:"sent_at,omitempty"`
}

type Service struct {
	pool   *pgxpool.Pool
	emails email.Sender
}

func NewService(pool *pgxpool.Pool, emails email.Sender) *Service {
	return &Service{pool: pool, emails: emails}
}

func (s *Service) Send(ctx context.Context, userID uuid.UUID, channel Channel, notifType, title, body string, data any, toEmail string) {
	// Best-effort: never panic, never break caller's financial flow.
	var dataJSON []byte
	if data != nil {
		dataJSON, _ = json.Marshal(data)
	}
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notifications (user_id, channel, type, title, body, data, status)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7)
		RETURNING id
	`, userID, channel, notifType, title, body, nullJSON(dataJSON), StatusPending).Scan(&id)
	if err != nil {
		slog.Error("notification insert failed", "user_id", userID, "type", notifType, "error", err)
		return
	}

	if channel != ChannelEmail {
		_, _ = s.pool.Exec(ctx, `UPDATE notifications SET status=$2, sent_at=NOW() WHERE id=$1`, id, StatusSent)
		return
	}
	if s.emails == nil || toEmail == "" {
		_, _ = s.pool.Exec(ctx, `UPDATE notifications SET status=$2, error_message=$3 WHERE id=$1`, id, StatusFailed, "email provider not configured or missing recipient")
		return
	}
	msgID, err := s.emails.Send(ctx, toEmail, title, body, "")
	if err != nil {
		slog.Error("notification email failed", "notification_id", id, "error", err)
		_, _ = s.pool.Exec(ctx, `UPDATE notifications SET status=$2, error_message=$3 WHERE id=$1`, id, StatusFailed, truncate(err.Error(), 500))
		return
	}
	_, _ = s.pool.Exec(ctx, `UPDATE notifications SET status=$2, provider_message_id=NULLIF($3,''), sent_at=NOW() WHERE id=$1`, id, StatusSent, msgID)
}

func (s *Service) ListByUser(ctx context.Context, userID uuid.UUID, limit int) ([]Notification, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, channel, type, title, body, data, status, created_at, sent_at
		FROM notifications WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.UserID, &n.Channel, &n.Type, &n.Title, &n.Body, &n.Data, &n.Status, &n.CreatedAt, &n.SentAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func nullJSON(b []byte) any {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return string(b)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
