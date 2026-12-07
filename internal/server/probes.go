package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// ReadyCheck returns nil when the service can answer questions now.
type ReadyCheck func(ctx context.Context) error

// readyTimeout bounds one readiness check, so a hanging database cannot hold
// the request open.
const readyTimeout = 2 * time.Second

// WithProbes serves the two Kubernetes probes and passes every other request to
// api. GET /healthz answers 200 while the process serves HTTP. GET /readyz runs
// ready and answers 200, or 503 when it fails; a nil ready means always ready.
// Both stay outside api, because the kubelet sends no X-Tenant header. Neither
// checks Ollama: when the model is down, /ask already answers 503 by itself,
// and a restart or a pod taken out of the Service would not bring it back.
func WithProbes(api http.Handler, ready ReadyCheck, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if ready != nil {
			ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
			defer cancel()
			if err := ready(ctx); err != nil {
				logger.Warn("not ready", "error", err)
				writeError(w, http.StatusServiceUnavailable, "not ready: the database is not reachable")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("/", api)
	return mux
}
