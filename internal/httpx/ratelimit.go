package httpx

import (
	"net"
	"net/http"
	"sync"
	"time"
)

type rateBucket struct {
	count     int
	windowEnd time.Time
}

type RateLimiter struct {
	mu        sync.Mutex
	limit     int
	window    time.Duration
	buckets   map[string]rateBucket
	lastSweep time.Time
}

func NewRateLimiter(perMinute int) *RateLimiter {
	if perMinute <= 0 {
		perMinute = 120
	}
	return &RateLimiter{
		limit:     perMinute,
		window:    time.Minute,
		buckets:   make(map[string]rateBucket),
		lastSweep: time.Now(),
	}
}

func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if !rl.allow(ip) {
			Error(w, r, http.StatusTooManyRequests, "rate_limited", "Too many requests. Please try again later.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (rl *RateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	if now.Sub(rl.lastSweep) > 5*time.Minute {
		for k, b := range rl.buckets {
			if now.After(b.windowEnd) {
				delete(rl.buckets, k)
			}
		}
		rl.lastSweep = now
	}
	b, ok := rl.buckets[key]
	if !ok || now.After(b.windowEnd) {
		rl.buckets[key] = rateBucket{count: 1, windowEnd: now.Add(rl.window)}
		return true
	}
	if b.count >= rl.limit {
		return false
	}
	b.count++
	rl.buckets[key] = b
	return true
}

func clientIP(r *http.Request) string {
	// Behind a single trusted proxy (Render) the proxy appends the connecting address, so the
	// RIGHTMOST X-Forwarded-For entry is the one we can trust. The leftmost is client-controlled and
	// would let an attacker rotate it to dodge rate limits.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		last := xff
		for i := len(xff) - 1; i >= 0; i-- {
			if xff[i] == ',' {
				last = xff[i+1:]
				break
			}
		}
		if ip := stringsTrim(last); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// ClientIP exposes the trusted client address to other packages.
func ClientIP(r *http.Request) string { return clientIP(r) }

func stringsTrim(s string) string {
	// small inline trim to avoid extra import
	start := 0
	end := len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}
