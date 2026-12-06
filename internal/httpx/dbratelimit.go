package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DBRateLimiter is a fixed-window limiter whose counters live in PostgreSQL, so the limit holds
// across every API instance (the in-memory limiter is per process). It is intended for sensitive
// endpoints (login, register, password reset). If the database is unreachable it fails open to the
// local limiter instead of locking every user out.
type DBRateLimiter struct {
	pool     *pgxpool.Pool
	name     string
	limit    int
	window   time.Duration
	fallback *RateLimiter
}

func NewDBRateLimiter(pool *pgxpool.Pool, name string, limit int, window time.Duration) *DBRateLimiter {
	if window < time.Second {
		window = time.Minute
	}
	return &DBRateLimiter{pool: pool, name: name, limit: limit, window: window, fallback: NewRateLimiter(limit)}
}

func (d *DBRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		start := time.Now().UTC().Truncate(d.window)
		var hits int
		err := d.pool.QueryRow(r.Context(), `INSERT INTO rate_limit_counters(bucket,window_start,hits) VALUES($1,$2,1)
			ON CONFLICT (bucket,window_start) DO UPDATE SET hits=rate_limit_counters.hits+1 RETURNING hits`,
			d.name+":"+ip, start).Scan(&hits)
		if err != nil {
			slog.Warn("db rate limiter unavailable, using local fallback", "error", err)
			if !d.fallback.allow(ip) {
				Error(w, r, http.StatusTooManyRequests, "rate_limited", "Too many requests. Please try again later.", nil)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if hits > d.limit {
			w.Header().Set("Retry-After", "60")
			Error(w, r, http.StatusTooManyRequests, "rate_limited", "Too many requests. Please try again later.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PurgeRateLimitCounters removes expired windows; called from the background worker.
func PurgeRateLimitCounters(ctx context.Context, pool *pgxpool.Pool) {
	_, _ = pool.Exec(ctx, `DELETE FROM rate_limit_counters WHERE window_start < NOW() - INTERVAL '1 hour'`)
}
