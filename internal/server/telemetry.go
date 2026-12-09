package server

import (
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/mystman/local-llm-tutor/internal/telemetry"
)

// Span and metric names of the server. gen_ai.retrieval and its attributes
// come from the GenAI conventions (see the telemetry package); the tutor.*
// names are ours.
const (
	spanAnswer    = "answer"
	spanRetrieval = "retrieval" // the conventions name it after gen_ai.operation.name

	attrTopK             = "gen_ai.retrieval.top_k"
	attrHits             = "tutor.retrieval.hits"
	attrTopScore         = "tutor.top_score"
	attrAttempts         = "tutor.attempts"
	attrRefused          = "tutor.refused"
	attrOutcome          = "tutor.outcome"
	metricRetrieval      = "gen_ai.retrieval.duration"
	metricQuestions      = "tutor.questions"
	opRetrieval          = "retrieval"
	outcomeAnswered      = "answered"
	outcomeThreshold     = "refused_threshold" // the best passage scored below -min-score; no model call
	outcomeNoSources     = "refused_model"     // the model cited no passage
	outcomeError         = "error"             // a status of 500 or more
	outcomeCanceled      = "canceled"          // the caller left
	instrumentationScope = "github.com/mystman/local-llm-tutor/internal/server"
)

// serverInstruments are the tracer and metric instruments of the handlers.
type serverInstruments struct {
	tracer            trace.Tracer
	retrievalDuration metric.Float64Histogram
	questions         metric.Int64Counter
}

// newServerInstruments builds the instruments from the given providers. As in
// internal/llm, an error means a mistake in a name or unit; it goes to
// OpenTelemetry's error handler, and the instrument still works as a no-op.
func newServerInstruments(tp trace.TracerProvider, mp metric.MeterProvider) serverInstruments {
	m := mp.Meter(instrumentationScope)
	var (
		ins        serverInstruments
		err1, err2 error
	)
	ins.tracer = tp.Tracer(instrumentationScope)
	ins.retrievalDuration, err1 = m.Float64Histogram(metricRetrieval, metric.WithUnit("s"),
		metric.WithDescription("The duration of a retrieval operation."), metric.WithExplicitBucketBoundaries(telemetry.DurationBuckets...))
	ins.questions, err2 = m.Int64Counter(metricQuestions, metric.WithUnit("{question}"),
		metric.WithDescription("Questions answered, refused or failed, by tenant and outcome."))
	if err := errors.Join(err1, err2); err != nil {
		otel.Handle(err)
	}
	return ins
}
