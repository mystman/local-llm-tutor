// Package telemetry sends traces and metrics over OTLP, when an endpoint is
// set, and holds the attribute names the packages share.
//
// The GenAI names come from the OpenTelemetry semantic conventions for
// generative AI, v0.1.0 (github.com/open-telemetry/semantic-conventions-genai,
// status Development). No Go package carried them when this was written
// (2026-12-09), so they are written out here and in internal/llm.
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// Attribute names used by more than one package.
const (
	// AttrOperation is gen_ai.operation.name: chat, embeddings or retrieval.
	AttrOperation = "gen_ai.operation.name"
	// AttrErrorType is error.type, set when an operation ended in an error.
	AttrErrorType = "error.type"
	// AttrTenant is ours, not a convention: the tenant's name, for showback.
	AttrTenant = "tutor.tenant"
)

// DurationBuckets are the histogram bounds, in seconds, that the conventions
// give for the inference and embeddings durations.
var DurationBuckets = []float64{0.01, 0.02, 0.04, 0.08, 0.16, 0.32, 0.64, 1.28, 2.56, 5.12, 10.24, 20.48, 40.96, 81.92}

// Tenant returns the tutor.tenant attribute for the tenant in ctx, or nothing
// when ctx carries no tenant name (the in-memory store has no tenants).
func Tenant(ctx context.Context) []attribute.KeyValue {
	name, ok := tenant.Name(ctx)
	if !ok {
		return nil
	}
	return []attribute.KeyValue{attribute.String(AttrTenant, name)}
}

// Setup installs the global tracer and meter providers when
// OTEL_EXPORTER_OTLP_ENDPOINT is set, and returns a function that sends what
// is left and stops them. Without the variable it installs nothing: the
// global providers stay no-op, and nothing is sent.
//
// The exporters read their settings from the standard OTEL_EXPORTER_OTLP_*
// variables; the service name is serviceName unless OTEL_SERVICE_NAME is set.
// Export errors go to logger.
func Setup(ctx context.Context, serviceName string, logger *slog.Logger) (shutdown func(context.Context) error, err error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func(context.Context) error { return nil }, nil
	}

	// Later detectors win, so OTEL_SERVICE_NAME overrides serviceName.
	res, err := resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(attribute.String("service.name", serviceName)),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, err
	}

	traceExp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	metricExp, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return nil, err
	}

	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(traceExp), sdktrace.WithResource(res))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp)), sdkmetric.WithResource(res))
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Warn("telemetry export failed", "error", err)
	}))

	return func(ctx context.Context) error {
		return errors.Join(tp.Shutdown(ctx), mp.Shutdown(ctx))
	}, nil
}
