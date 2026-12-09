package server

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// RequireToken passes a request on with its tenant's ID and name in the context, taken
// from a signed token instead of the X-Tenant header. It replaces
// RequireTenant when sign-in is on.
//
// The request must carry "Authorization: Bearer <token>". The verifier checks
// the signature against the identity provider's keys, the issuer (iss), that
// the token was issued for the web form's client (aud), and the expiry.
// Missing or failing any of these gives 401.
//
// The tenant is the token's one group: Dex puts a user's groups into the
// groups claim, and each user here belongs to exactly one, named as in the
// tenants table. No group, more than one, or an unknown name gives 403: the
// token is genuine, but it names no tenant this service knows. A failed
// lookup gives 503, as in RequireTenant.
func RequireToken(next http.Handler, verifier *oidc.IDTokenVerifier, lookup TenantLookup, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := bearerToken(r)
		if !ok {
			// RFC 6750, section 3: no error code when the request has no token.
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "sign in first: the Authorization header has no bearer token")
			return
		}
		tok, err := verifier.Verify(r.Context(), raw)
		if err != nil {
			logger.Warn("token rejected", "error", err)
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "the token is not valid; sign in again")
			return
		}
		var claims struct {
			Groups []string `json:"groups"`
		}
		if err := tok.Claims(&claims); err != nil {
			logger.Warn("token claims unreadable", "subject", tok.Subject, "error", err)
			writeError(w, http.StatusForbidden, "the token names no tenant")
			return
		}
		if len(claims.Groups) != 1 {
			logger.Warn("token without exactly one group", "subject", tok.Subject, "groups", len(claims.Groups))
			writeError(w, http.StatusForbidden, "the token names no tenant")
			return
		}
		id, ok, err := lookup(r.Context(), claims.Groups[0])
		if err != nil {
			logger.Error("tenant lookup failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "the tenant could not be checked")
			return
		}
		if !ok {
			logger.Warn("token names an unknown tenant", "subject", tok.Subject)
			writeError(w, http.StatusForbidden, "the token names no tenant")
			return
		}
		next.ServeHTTP(w, r.WithContext(tenant.WithName(tenant.With(r.Context(), id), claims.Groups[0])))
	})
}

// bearerToken returns the token of an "Authorization: Bearer <token>" header.
// The scheme name is case-insensitive (RFC 9110, section 11.1).
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}
