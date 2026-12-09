package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// TenantLookup returns the ID of the tenant with this name; ok is false when
// there is none.
type TenantLookup func(ctx context.Context, name string) (id string, ok bool, err error)

// RequireTenant passes a request on with its tenant's ID and name in the
// context, taken from the X-Tenant header. A missing or unknown tenant gets
// 400, a failed lookup 503.
//
// It stands in for sign-in: anyone can name any tenant. With sign-in on,
// RequireToken takes the tenant from the token instead.
func RequireTenant(next http.Handler, lookup TenantLookup, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.Header.Get("X-Tenant"))
		if name == "" {
			reject(w, logger, "the X-Tenant header is missing")
			return
		}
		id, ok, err := lookup(r.Context(), name)
		if err != nil {
			logger.Error("tenant lookup failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "the tenant could not be checked")
			return
		}
		if !ok {
			reject(w, logger, "unknown tenant")
			return
		}
		next.ServeHTTP(w, r.WithContext(tenant.WithName(tenant.With(r.Context(), id), name)))
	})
}
