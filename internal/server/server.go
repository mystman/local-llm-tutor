// Package server is the HTTP side of the tutor: routes, input checks, and the
// translation of model results and failures into HTTP answers. It talks to the
// model only through llm.Client.
package server

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/mystman/local-llm-tutor/internal/llm"
)

// Server carries what the handlers need. main builds it once.
type Server struct {
	client  llm.Client
	logger  *slog.Logger
	timeout time.Duration // deadline for one model call
}

// New returns the HTTP handler for the whole service.
func New(client llm.Client, logger *slog.Logger, timeout time.Duration) http.Handler {
	s := &Server{client: client, logger: logger, timeout: timeout}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /ask", s.handleAsk)
	return mux
}
