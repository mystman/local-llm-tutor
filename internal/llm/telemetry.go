package llm

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/mystman/local-llm-tutor/internal/telemetry"
)

// Names from the OpenTelemetry semantic conventions for generative AI,
// v0.1.0, status Development. See the telemetry package for why they are
// written out.
const (
	attrProvider        = "gen_ai.provider.name"
	attrRequestModel    = "gen_ai.request.model"
	attrResponseModel   = "gen_ai.response.model"
	attrInputTokens     = "gen_ai.usage.input_tokens"
	attrOutputTokens    = "gen_ai.usage.output_tokens" // includes thinking tokens, as the conventions ask and Ollama counts
	attrCacheReadTokens = "gen_ai.usage.cache_read.input_tokens"
	attrDimensions      = "gen_ai.embeddings.dimension.count"
	attrModality        = "gen_ai.token.modality"
	attrServerAddress   = "server.address"
	attrServerPort      = "server.port"

	metricInferenceDuration = "gen_ai.client.inference.duration"
	metricInputTokens       = "gen_ai.client.inference.usage.input_tokens"
	metricOutputTokens      = "gen_ai.client.inference.usage.output_tokens"
	metricCacheReadTokens   = "gen_ai.client.inference.usage.cache_read.input_tokens"
	metricEmbedDuration     = "gen_ai.client.embeddings.duration"
	metricEmbedTokens       = "gen_ai.client.embeddings.operation.input_tokens"

	providerOllama = "ollama"
	opChat         = "chat"
	opEmbeddings   = "embeddings"
)

// tokenBuckets are the histogram bounds the conventions give for token counts.
var tokenBuckets = []float64{1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864}

// instruments are the tracer and metric instruments of the Ollama clients.
type instruments struct {
	tracer            trace.Tracer
	inferenceDuration metric.Float64Histogram
	inputTokens       metric.Int64Counter
	outputTokens      metric.Int64Counter
	cacheReadTokens   metric.Int64Counter
	embedDuration     metric.Float64Histogram
	embedTokens       metric.Int64Histogram
}

// newInstruments builds the instruments from the given providers. An
// instrument fails only on an invalid name or unit, a mistake in this file;
// the error goes to OpenTelemetry's error handler, and the instrument returned
// with it still works as a no-op.
func newInstruments(tp trace.TracerProvider, mp metric.MeterProvider) instruments {
	const scope = "github.com/mystman/local-llm-tutor/internal/llm"
	m := mp.Meter(scope)
	var (
		ins  instruments
		errs [6]error
	)
	ins.tracer = tp.Tracer(scope)
	ins.inferenceDuration, errs[0] = m.Float64Histogram(metricInferenceDuration, metric.WithUnit("s"),
		metric.WithDescription("GenAI client inference operation duration."), metric.WithExplicitBucketBoundaries(telemetry.DurationBuckets...))
	ins.inputTokens, errs[1] = m.Int64Counter(metricInputTokens, metric.WithUnit("{token}"),
		metric.WithDescription("The number of input (prompt) tokens used, including cached tokens."))
	ins.outputTokens, errs[2] = m.Int64Counter(metricOutputTokens, metric.WithUnit("{token}"),
		metric.WithDescription("The number of output (completion) tokens used, including reasoning tokens."))
	ins.cacheReadTokens, errs[3] = m.Int64Counter(metricCacheReadTokens, metric.WithUnit("{token}"),
		metric.WithDescription("The number of input tokens served from a provider-managed cache."))
	ins.embedDuration, errs[4] = m.Float64Histogram(metricEmbedDuration, metric.WithUnit("s"),
		metric.WithDescription("GenAI client embeddings operation duration."), metric.WithExplicitBucketBoundaries(telemetry.DurationBuckets...))
	ins.embedTokens, errs[5] = m.Int64Histogram(metricEmbedTokens, metric.WithUnit("{token}"),
		metric.WithDescription("The number of input tokens used per embeddings operation."), metric.WithExplicitBucketBoundaries(tokenBuckets...))
	if err := errors.Join(errs[:]...); err != nil {
		otel.Handle(err)
	}
	return ins
}

// globalInstruments builds the instruments from the global providers, which
// telemetry.Setup installs when an OTLP endpoint is set.
func globalInstruments() instruments {
	return newInstruments(otel.GetTracerProvider(), otel.GetMeterProvider())
}

// serverAttrs returns server.address and server.port of the Ollama server.
func serverAttrs(base *url.URL) []attribute.KeyValue {
	attrs := []attribute.KeyValue{attribute.String(attrServerAddress, base.Hostname())}
	if port, err := strconv.Atoi(base.Port()); err == nil {
		attrs = append(attrs, attribute.Int(attrServerPort, port))
	}
	return attrs
}

// ErrorType returns a short, fixed name for err, for the error.type
// attribute: timeout, canceled, unavailable, or _OTHER, the conventions'
// value for anything else.
func ErrorType(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	default:
		return "_OTHER"
	}
}

// failSpan marks span as failed with err and returns the error.type attribute.
func failSpan(span trace.Span, err error) attribute.KeyValue {
	et := attribute.String(telemetry.AttrErrorType, ErrorType(err))
	span.SetAttributes(et)
	span.SetStatus(codes.Error, err.Error())
	return et
}

// startTimed starts a span at a time taken here, so the span and the duration
// metric can use the same start and end.
func startTimed(ctx context.Context, tracer trace.Tracer, name string, attrs []attribute.KeyValue) (context.Context, trace.Span, time.Time) {
	start := time.Now()
	ctx, span := tracer.Start(ctx, name,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithTimestamp(start), trace.WithAttributes(attrs...))
	return ctx, span, start
}
