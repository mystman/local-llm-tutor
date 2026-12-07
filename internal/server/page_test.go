package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The page loads without X-Tenant, while /jobs behind it still needs one.
func TestWithPageServesTheFormOutsideTheTenantCheck(t *testing.T) {
	lookup := func(ctx context.Context, name string) (string, bool, error) { return "id-" + name, true, nil }
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := WithPage(RequireTenant(jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}), lookup, logger))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /: status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", got)
	}
	if !strings.Contains(rec.Body.String(), `<form id="ask">`) {
		t.Error("GET / did not return the form")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(questionBody)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST /jobs without X-Tenant: status %d, want 400", rec.Code)
	}
}
