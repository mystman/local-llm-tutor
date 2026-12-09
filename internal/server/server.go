// Package server is the HTTP side of the tutor: routes, input checks, and the
// translation of search and model results and failures into HTTP answers. It
// reaches the model only through llm.Client and the index only through Searcher.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

// Searcher finds the chunks that best match a question, best first.
type Searcher interface {
	Search(ctx context.Context, question string, k int) ([]retrieval.Hit, error)
}

// Config holds the settings of the /ask handler.
type Config struct {
	// Timeout is the deadline for one request: the search, the model call and
	// its retry together.
	Timeout time.Duration
	// TopK is how many chunks go into the prompt.
	TopK int
	// MinScore: when the best chunk scores below this, the service refuses
	// without calling the chat model.
	MinScore float64
}

// Server carries what the handlers need. main builds it once.
type Server struct {
	client   llm.Client
	searcher Searcher
	logger   *slog.Logger
	cfg      Config
	jobs     *jobStore
	tel      serverInstruments
}

// New returns the HTTP handler for the whole service. Spans and metrics go to
// the global providers, which telemetry.Setup installs when an OTLP endpoint
// is set; otherwise they are dropped.
func New(client llm.Client, searcher Searcher, logger *slog.Logger, cfg Config) http.Handler {
	return newHandler(client, searcher, logger, cfg, otel.GetTracerProvider(), otel.GetMeterProvider())
}

// newHandler is New with the providers given, for tests.
func newHandler(client llm.Client, searcher Searcher, logger *slog.Logger, cfg Config, tp trace.TracerProvider, mp metric.MeterProvider) http.Handler {
	s := &Server{client: client, searcher: searcher, logger: logger, cfg: cfg, jobs: newJobStore(), tel: newServerInstruments(tp, mp)}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /ask", s.handleAsk)
	mux.HandleFunc("POST /jobs", s.handleCreateJob)
	mux.HandleFunc("GET /jobs/{id}", s.handleGetJob)
	return mux
}
