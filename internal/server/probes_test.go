package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// probeHandler puts the probes in front of a tenant check, as main does.
func probeHandler(ready ReadyCheck) http.Handler {
	lookup := func(ctx context.Context, name string) (string, bool, error) { return "id-" + name, true, nil }
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := RequireTenant(jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}), lookup, logger)
	return WithProbes(api, ready, logger)
}

func get(h http.Handler, path string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

// The kubelet sends no X-Tenant header, so the probes must not need one.
func TestProbesAnswerWithoutATenant(t *testing.T) {
	h := probeHandler(func(context.Context) error { return nil })
	if got := get(h, "/healthz"); got != http.StatusOK {
		t.Errorf("GET /healthz: status %d, want 200", got)
	}
	if got := get(h, "/readyz"); got != http.StatusOK {
		t.Errorf("GET /readyz: status %d, want 200", got)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(questionBody)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST /jobs without X-Tenant: status %d, want 400", rec.Code)
	}
}

func TestReadyzFollowsTheCheck(t *testing.T) {
	down := probeHandler(func(context.Context) error { return errors.New("connection refused") })
	if got := get(down, "/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("failing check: status %d, want 503", got)
	}
	if got := get(down, "/healthz"); got != http.StatusOK {
		t.Errorf("failing check: /healthz status %d, want 200 (liveness ignores the database)", got)
	}
	if got := get(probeHandler(nil), "/readyz"); got != http.StatusOK {
		t.Errorf("no check: status %d, want 200", got)
	}
}

// A check that never returns must not hold the probe open.
func TestReadyzGivesUpOnAHangingCheck(t *testing.T) {
	h := probeHandler(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if got := get(h, "/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("hanging check: status %d, want 503", got)
	}
}
