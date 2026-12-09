package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// telemetryRun is one /ask request with its spans, metrics and log.
type telemetryRun struct {
	status int
	spans  map[string]sdktrace.ReadOnlySpan // by name; the tests make each name once
	reader *sdkmetric.ManualReader
	log    string
}

func askWithTelemetry(t *testing.T, client *fakeClient, searcher *fakeSearcher) telemetryRun {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	h := newHandler(client, searcher, logger, Config{Timeout: 5 * time.Second, TopK: testTopK, MinScore: testMinScore}, tp, mp)

	req := httptest.NewRequest(http.MethodPost, "/ask", strings.NewReader(`{"question":"What is a controller?"}`))
	req = req.WithContext(tenant.WithName(tenant.With(req.Context(), "id-a"), "School A"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	run := telemetryRun{status: rec.Code, spans: map[string]sdktrace.ReadOnlySpan{}, reader: reader, log: logBuf.String()}
	for _, s := range spans.Ended() {
		run.spans[s.Name()] = s
	}
	return run
}

func (r telemetryRun) attr(t *testing.T, span, key string) string {
	t.Helper()
	s, ok := r.spans[span]
	if !ok {
		t.Fatalf("no %q span", span)
	}
	for _, kv := range s.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}

// questions returns the tutor.questions data points as outcome -> count, and
// checks that each carries the tenant.
func (r telemetryRun) questions(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricQuestions {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if v, _ := dp.Attributes.Value(attribute.Key("tutor.tenant")); v.AsString() != "School A" {
					t.Errorf("tutor.questions without the tenant: %v", dp.Attributes)
				}
				v, _ := dp.Attributes.Value(attribute.Key(attrOutcome))
				out[v.AsString()] += dp.Value
			}
		}
	}
	return out
}

func TestTelemetryOutcomes(t *testing.T) {
	low := []retrieval.Hit{{Chunk: retrieval.Chunk{ID: "a.md#x", Text: "x"}, Score: 0.50}}
	cases := []struct {
		name     string
		client   *fakeClient
		searcher *fakeSearcher
		status   int
		outcome  string
		refused  string
		attempts string
	}{
		{"answered", &fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}, http.StatusOK, outcomeAnswered, "false", "1"},
		{"retry, then answered", &fakeClient{replies: []string{"not json", validReply}}, &fakeSearcher{hits: goodHits()}, http.StatusOK, outcomeAnswered, "false", "2"},
		{"below the threshold", &fakeClient{}, &fakeSearcher{hits: low}, http.StatusOK, outcomeThreshold, "true", "0"},
		{"model cites nothing", &fakeClient{replies: []string{`{"answer":"Not in the passages.","sources":[],"confidence":"low"}`}}, &fakeSearcher{hits: goodHits()}, http.StatusOK, outcomeNoSources, "true", "1"},
		{"search fails", &fakeClient{}, &fakeSearcher{err: errors.New("boom")}, http.StatusBadGateway, outcomeError, "false", "0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := askWithTelemetry(t, tc.client, tc.searcher)
			if run.status != tc.status {
				t.Fatalf("status = %d, want %d", run.status, tc.status)
			}
			if got := run.attr(t, spanAnswer, attrOutcome); got != tc.outcome {
				t.Errorf("outcome = %q, want %q", got, tc.outcome)
			}
			if got := run.attr(t, spanAnswer, attrRefused); got != tc.refused {
				t.Errorf("refused = %q, want %q", got, tc.refused)
			}
			if got := run.attr(t, spanAnswer, attrAttempts); got != tc.attempts {
				t.Errorf("attempts = %q, want %q", got, tc.attempts)
			}
			if got := run.attr(t, spanAnswer, "tutor.tenant"); got != "School A" {
				t.Errorf("tenant = %q, want School A", got)
			}
			if got := run.questions(t); len(got) != 1 || got[tc.outcome] != 1 {
				t.Errorf("tutor.questions = %v, want %s: 1", got, tc.outcome)
			}
		})
	}
}

func TestTelemetryRetrievalSpanIsUnderAnswer(t *testing.T) {
	run := askWithTelemetry(t, &fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()})
	answer, retr := run.spans[spanAnswer], run.spans[spanRetrieval]
	if retr == nil {
		t.Fatal("no retrieval span")
	}
	if retr.Parent().SpanID() != answer.SpanContext().SpanID() {
		t.Error("the retrieval span is not a child of the answer span")
	}
	if got := run.attr(t, spanRetrieval, "gen_ai.operation.name"); got != "retrieval" {
		t.Errorf("operation = %q, want retrieval", got)
	}
	if got := run.attr(t, spanRetrieval, attrTopK); got != "3" {
		t.Errorf("top_k = %q, want 3", got)
	}
	if got := run.attr(t, spanRetrieval, attrHits); got != "2" {
		t.Errorf("hits = %q, want 2", got)
	}
	traceID := answer.SpanContext().TraceID().String()
	if !strings.Contains(run.log, `"trace_id":"`+traceID+`"`) {
		t.Errorf("the log lines do not carry trace_id %s:\n%s", traceID, run.log)
	}
}

func TestTelemetrySearchError(t *testing.T) {
	run := askWithTelemetry(t, &fakeClient{}, &fakeSearcher{err: context.DeadlineExceeded})
	if run.status != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", run.status)
	}
	if got := run.attr(t, spanRetrieval, "error.type"); got != "timeout" {
		t.Errorf("retrieval error.type = %q, want timeout", got)
	}
	if run.spans[spanAnswer].Status().Code != codes.Error {
		t.Error("answer span status is not Error for a 504")
	}
}
