package auth

import (
	"net/http"
	"strings"

	"github.com/recoding/paysplit/internal/httpx"
)

func Middleware(jwtm *JWTManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authz := r.Header.Get("Authorization")
			if authz == "" {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Missing authorization header", nil)
				return
			}
			parts := strings.SplitN(authz, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Invalid authorization header", nil)
				return
			}
			claims, err := jwtm.Parse(strings.TrimSpace(parts[1]))
			if err != nil || claims.TokenType != TokenTypeAccess {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Invalid or expired access token", nil)
				return
			}
			uid, err := parseUUID(claims.UserID)
			if err != nil {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Invalid token subject", nil)
				return
			}
			ctx := WithUser(r.Context(), uid, claims.Email)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserIDFromContext(r.Context()); !ok {
			httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}
