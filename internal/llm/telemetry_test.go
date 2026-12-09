package llm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// recorder collects the spans and metrics of one test.
type recorder struct {
	spans  *tracetest.SpanRecorder
	reader *sdkmetric.ManualReader
	ins    instruments
}

func newRecorder() *recorder {
	r := &recorder{spans: tracetest.NewSpanRecorder(), reader: sdkmetric.NewManualReader()}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(r.spans))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(r.reader))
	r.ins = newInstruments(tp, mp)
	return r
}

// metric returns the named metric, or nil when nothing was recorded for it.
func (r *recorder) metric(t *testing.T, name string) *metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for i := range sm.Metrics {
			if sm.Metrics[i].Name == name {
				return &sm.Metrics[i]
			}
		}
	}
	return nil
}

// sum returns the one data point of an int counter.
func sum(t *testing.T, m *metricdata.Metrics) metricdata.DataPoint[int64] {
	t.Helper()
	if m == nil {
		t.Fatal("metric not recorded")
	}
	s, ok := m.Data.(metricdata.Sum[int64])
	if !ok || len(s.DataPoints) != 1 {
		t.Fatalf("%s: want one int64 sum data point, got %#v", m.Name, m.Data)
	}
	return s.DataPoints[0]
}

// histogramCount returns how many values the one data point of a histogram holds.
func histogramCount[N int64 | float64](t *testing.T, m *metricdata.Metrics) (uint64, attribute.Set) {
	t.Helper()
	if m == nil {
		t.Fatal("metric not recorded")
	}
	h, ok := m.Data.(metricdata.Histogram[N])
	if !ok || len(h.DataPoints) != 1 {
		t.Fatalf("%s: want one histogram data point, got %#v", m.Name, m.Data)
	}
	return h.DataPoints[0].Count, h.DataPoints[0].Attributes
}

func attrOf(set attribute.Set, key string) string {
	v, _ := set.Value(attribute.Key(key))
	return v.String()
}

func spanAttr(s sdktrace.ReadOnlySpan, key string) string {
	for _, kv := range s.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}

// fakeOllama answers /api/chat and /api/embed with the given bodies.
func fakeOllama(t *testing.T, status int, body string) *url.URL {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u
}

func withTenant(name string) context.Context {
	return tenant.WithName(tenant.With(context.Background(), "id"), name)
}

func TestAnswerRecordsTokens(t *testing.T) {
	rec := newRecorder()
	base := fakeOllama(t, http.StatusOK,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"391","thinking":"..."},"done":true,`+
			`"prompt_eval_count":26,"eval_count":755,"prompt_eval_cached_count":10}`)
	o := newOllama(base, http.DefaultClient, "qwen3:8b", rec.ins)

	res, err := o.Answer(withTenant("School A"), "What is 17 times 23?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.InputTokens != 26 || res.OutputTokens != 755 || res.CachedInputTokens != 10 {
		t.Errorf("Result tokens = %d, %d, %d; want 26, 755, 10", res.InputTokens, res.OutputTokens, res.CachedInputTokens)
	}

	spans := rec.spans.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "chat qwen3:8b" || s.SpanKind() != trace.SpanKindClient {
		t.Errorf("span = %q, kind %v; want %q, client", s.Name(), s.SpanKind(), "chat qwen3:8b")
	}
	for key, want := range map[string]string{
		"gen_ai.operation.name":                "chat",
		"gen_ai.provider.name":                 "ollama",
		"gen_ai.request.model":                 "qwen3:8b",
		"gen_ai.response.model":                "qwen3:8b",
		"gen_ai.usage.input_tokens":            "26",
		"gen_ai.usage.output_tokens":           "755",
		"gen_ai.usage.cache_read.input_tokens": "10",
		"server.address":                       "127.0.0.1",
	} {
		if got := spanAttr(s, key); got != want {
			t.Errorf("span %s = %q, want %q", key, got, want)
		}
	}

	for name, want := range map[string]int64{
		"gen_ai.client.inference.usage.input_tokens":            26,
		"gen_ai.client.inference.usage.output_tokens":           755,
		"gen_ai.client.inference.usage.cache_read.input_tokens": 10,
	} {
		dp := sum(t, rec.metric(t, name))
		if dp.Value != want {
			t.Errorf("%s = %d, want %d", name, dp.Value, want)
		}
		if got := attrOf(dp.Attributes, "tutor.tenant"); got != "School A" {
			t.Errorf("%s tutor.tenant = %q, want %q", name, got, "School A")
		}
		if got := attrOf(dp.Attributes, "gen_ai.token.modality"); got != "text" {
			t.Errorf("%s gen_ai.token.modality = %q, want text", name, got)
		}
	}
	if n, _ := histogramCount[float64](t, rec.metric(t, "gen_ai.client.inference.duration")); n != 1 {
		t.Errorf("inference.duration count = %d, want 1", n)
	}
}

func TestAnswerWithoutCacheOrTenant(t *testing.T) {
	rec := newRecorder()
	base := fakeOllama(t, http.StatusOK,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"ok"},"done":true,"prompt_eval_count":5,"eval_count":7}`)
	o := newOllama(base, http.DefaultClient, "qwen3:8b", rec.ins)

	if _, err := o.Answer(context.Background(), "q", nil); err != nil {
		t.Fatal(err)
	}
	if m := rec.metric(t, "gen_ai.client.inference.usage.cache_read.input_tokens"); m != nil {
		t.Errorf("cache_read recorded with no cached tokens: %#v", m.Data)
	}
	dp := sum(t, rec.metric(t, "gen_ai.client.inference.usage.input_tokens"))
	if dp.Attributes.HasValue("tutor.tenant") {
		t.Error("tutor.tenant set without a tenant in the context")
	}
}

func TestAnswerError(t *testing.T) {
	rec := newRecorder()
	base := fakeOllama(t, http.StatusInternalServerError, `{"error":"model crashed"}`)
	o := newOllama(base, http.DefaultClient, "qwen3:8b", rec.ins)

	if _, err := o.Answer(context.Background(), "q", nil); err == nil {
		t.Fatal("want an error")
	}
	s := rec.spans.Ended()[0]
	if s.Status().Code != codes.Error || spanAttr(s, "error.type") != "_OTHER" {
		t.Errorf("span status %v, error.type %q; want Error, _OTHER", s.Status().Code, spanAttr(s, "error.type"))
	}
	if m := rec.metric(t, "gen_ai.client.inference.usage.input_tokens"); m != nil {
		t.Error("tokens recorded for a failed call")
	}
	_, attrs := histogramCount[float64](t, rec.metric(t, "gen_ai.client.inference.duration"))
	if got := attrOf(attrs, "error.type"); got != "_OTHER" {
		t.Errorf("duration error.type = %q, want _OTHER", got)
	}
}

func TestAnswerUnavailable(t *testing.T) {
	// A port nobody listens on: the connection is refused.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	base, _ := url.Parse("http://" + addr)

	rec := newRecorder()
	o := newOllama(base, http.DefaultClient, "qwen3:8b", rec.ins)
	_, err = o.Answer(context.Background(), "q", nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if got := spanAttr(rec.spans.Ended()[0], "error.type"); got != "unavailable" {
		t.Errorf("error.type = %q, want unavailable", got)
	}
}

func TestEmbedRecordsTokens(t *testing.T) {
	rec := newRecorder()
	base := fakeOllama(t, http.StatusOK,
		`{"model":"embeddinggemma-2:270m","embeddings":[[0.1,0.2],[0.3,0.4],[0.5,0.6]],"prompt_eval_count":12}`)
	e := newOllamaEmbedder(base, http.DefaultClient, "embeddinggemma-2:270m", rec.ins)

	if _, err := e.Embed(withTenant("School B"), []string{"a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	s := rec.spans.Ended()[0]
	if s.Name() != "embeddings embeddinggemma-2:270m" || s.SpanKind() != trace.SpanKindClient {
		t.Errorf("span = %q, kind %v", s.Name(), s.SpanKind())
	}
	if got := spanAttr(s, "gen_ai.usage.input_tokens"); got != "12" {
		t.Errorf("span input tokens = %q, want 12", got)
	}
	if got := spanAttr(s, "gen_ai.embeddings.dimension.count"); got != "2" {
		t.Errorf("dimension count = %q, want 2", got)
	}
	m := rec.metric(t, "gen_ai.client.embeddings.operation.input_tokens")
	n, attrs := histogramCount[int64](t, m)
	if n != 1 || attrOf(attrs, "tutor.tenant") != "School B" {
		t.Errorf("embeddings tokens: count %d, tenant %q; want 1, School B", n, attrOf(attrs, "tutor.tenant"))
	}
	if h := m.Data.(metricdata.Histogram[int64]); h.DataPoints[0].Sum != 12 {
		t.Errorf("embeddings tokens sum = %d, want 12", h.DataPoints[0].Sum)
	}
}

func TestEmbedWrongVectorCount(t *testing.T) {
	rec := newRecorder()
	base := fakeOllama(t, http.StatusOK, `{"model":"m","embeddings":[[0.1]],"prompt_eval_count":3}`)
	e := newOllamaEmbedder(base, http.DefaultClient, "m", rec.ins)

	if _, err := e.Embed(context.Background(), []string{"a", "b"}); err == nil {
		t.Fatal("want an error for one vector for two texts")
	}
	if s := rec.spans.Ended()[0]; s.Status().Code != codes.Error {
		t.Errorf("span status = %v, want Error", s.Status().Code)
	}
}
