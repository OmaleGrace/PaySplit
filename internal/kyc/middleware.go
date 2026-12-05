package kyc

import (
	"net/http"

	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/httpx"
)

// RequireVerified blocks requests unless the authenticated user has a verified KYC tier.
func RequireVerified(svc *Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, ok := auth.UserIDFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required", nil)
				return
			}
			verified, tier, err := svc.IsVerified(r.Context(), userID)
			if err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			if !verified || tier <= 0 {
				httpx.Error(w, r, http.StatusForbidden, "kyc_required", "KYC verification is required before performing this action", map[string]any{"tier": tier})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
