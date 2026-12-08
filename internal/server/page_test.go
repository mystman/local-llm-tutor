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
	h := WithPage(RequireTenant(jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}), lookup, logger), SignIn{})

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

// /auth-config tells the form whether to sign in, without a tenant or token.
func TestAuthConfig(t *testing.T) {
	lookup := func(ctx context.Context, name string) (string, bool, error) { return "id-" + name, true, nil }
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := RequireTenant(jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}), lookup, logger)

	rec := httptest.NewRecorder()
	WithPage(api, SignIn{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth-config", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("sign-in off: status %d, want 404", rec.Code)
	}

	on := SignIn{Issuer: "http://localhost:5556/dex", ClientID: "tutor-web"}
	rec = httptest.NewRecorder()
	WithPage(api, on).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth-config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in on: status %d, want 200", rec.Code)
	}
	want := `{"issuer":"http://localhost:5556/dex","client_id":"tutor-web"}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}
