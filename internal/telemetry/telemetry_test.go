package telemetry

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// restoreGlobals puts the global providers back after a test that sets them.
func restoreGlobals(t *testing.T) {
	tp, mp := otel.GetTracerProvider(), otel.GetMeterProvider()
	t.Cleanup(func() {
		otel.SetTracerProvider(tp)
		otel.SetMeterProvider(mp)
	})
}

func TestSetupWithoutEndpointInstallsNothing(t *testing.T) {
	restoreGlobals(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := Setup(context.Background(), "tutor", discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider); ok {
		t.Error("a tracer provider was installed with no endpoint")
	}
	if _, ok := otel.GetMeterProvider().(*sdkmetric.MeterProvider); ok {
		t.Error("a meter provider was installed with no endpoint")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestSetupWithEndpointInstallsProviders(t *testing.T) {
	restoreGlobals(t)
	// Nothing listens here; Setup must not connect yet.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	shutdown, err := Setup(context.Background(), "tutor", discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider); !ok {
		t.Error("no tracer provider installed")
	}
	if _, ok := otel.GetMeterProvider().(*sdkmetric.MeterProvider); !ok {
		t.Error("no meter provider installed")
	}
	// Shutdown tries a last export, which fails here; only that it returns matters.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = shutdown(ctx)
}

func TestTenant(t *testing.T) {
	if got := Tenant(context.Background()); got != nil {
		t.Errorf("no tenant: got %v, want nothing", got)
	}
	got := Tenant(tenant.WithName(context.Background(), "School B"))
	if len(got) != 1 || string(got[0].Key) != AttrTenant || got[0].Value.AsString() != "School B" {
		t.Errorf("got %v, want tutor.tenant=School B", got)
	}
}
