package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

func TestRequireTenant(t *testing.T) {
	lookup := func(_ context.Context, name string) (string, bool, error) {
		switch name {
		case "School A":
			return "id-a", true, nil
		case "broken":
			return "", false, errors.New("database down")
		}
		return "", false, nil
	}
	cases := []struct {
		name       string
		header     string
		wantStatus int
		wantTenant string // the tenant ID the next handler sees; empty when it must not run
	}{
		{"known tenant", "School A", http.StatusOK, "id-a"},
		{"spaces around the name", "  School A ", http.StatusOK, "id-a"},
		{"no header", "", http.StatusBadRequest, ""},
		{"only spaces", "   ", http.StatusBadRequest, ""},
		{"unknown tenant", "School Z", http.StatusBadRequest, ""},
		{"lookup fails", "broken", http.StatusServiceUnavailable, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, ok := tenant.From(r.Context())
				if !ok {
					t.Error("next handler ran without a tenant")
				}
				if name, _ := tenant.Name(r.Context()); name != "School A" {
					t.Errorf("tenant name = %q, want %q", name, "School A")
				}
				seen = id
			})
			req := httptest.NewRequest(http.MethodPost, "/ask", nil)
			if tc.header != "" {
				req.Header.Set("X-Tenant", tc.header)
			}
			rec := httptest.NewRecorder()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			RequireTenant(next, lookup, logger).ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if seen != tc.wantTenant {
				t.Errorf("next handler saw tenant %q, want %q", seen, tc.wantTenant)
			}
		})
	}
}
