package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mystman/local-llm-tutor/internal/llm"
)

const validReply = `{"answer":"A vector is a list of numbers.","sources":[],"confidence":"high"}`

// fakeClient stands in for the model. It returns the replies in order (the
// last one repeats), or fails with err, or blocks until the context ends.
type fakeClient struct {
	replies []string
	err     error
	block   bool
	calls   int
}

func (f *fakeClient) Answer(ctx context.Context, prompt string, schema json.RawMessage) (llm.Result, error) {
	f.calls++
	if f.block {
		<-ctx.Done()
		return llm.Result{}, ctx.Err()
	}
	if f.err != nil {
		return llm.Result{}, f.err
	}
	i := min(f.calls-1, len(f.replies)-1)
	return llm.Result{Answer: f.replies[i], Model: "fake"}, nil
}

func post(t *testing.T, client llm.Client, timeout time.Duration, body string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(client, logger, timeout)
	req := httptest.NewRequest(http.MethodPost, "/ask", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAsk(t *testing.T) {
	long := fmt.Sprintf(`{"question": %q}`, strings.Repeat("a", maxQuestionRunes+1))

	tests := []struct {
		name      string
		client    *fakeClient
		timeout   time.Duration
		body      string
		wantCode  int
		wantCalls int
	}{
		{
			name:      "valid question",
			client:    &fakeClient{replies: []string{validReply}},
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusOK,
			wantCalls: 1,
		},
		{
			name:      "invalid reply then valid reply: one retry",
			client:    &fakeClient{replies: []string{"not json", validReply}},
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusOK,
			wantCalls: 2,
		},
		{
			name:      "invalid reply twice: one retry, then 502",
			client:    &fakeClient{replies: []string{"not json"}},
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusBadGateway,
			wantCalls: 2,
		},
		{
			name:      "model server unavailable: 503, no retry",
			client:    &fakeClient{err: fmt.Errorf("%w: connection refused", llm.ErrUnavailable)},
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusServiceUnavailable,
			wantCalls: 1,
		},
		{
			name:      "deadline passes while the model works: 504",
			client:    &fakeClient{block: true},
			timeout:   20 * time.Millisecond,
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusGatewayTimeout,
			wantCalls: 1,
		},
		{
			name:      "other model error: 502, no retry",
			client:    &fakeClient{err: errors.New("boom")},
			body:      `{"question": "What is a vector?"}`,
			wantCode:  http.StatusBadGateway,
			wantCalls: 1,
		},
		{
			name:     "empty question: 400, model not called",
			client:   &fakeClient{replies: []string{validReply}},
			body:     `{"question": "   "}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "oversized question: 400, model not called",
			client:   &fakeClient{replies: []string{validReply}},
			body:     long,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "body is not JSON: 400, model not called",
			client:   &fakeClient{replies: []string{validReply}},
			body:     `what is a vector`,
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeout := tt.timeout
			if timeout == 0 {
				timeout = 5 * time.Second
			}
			rec := post(t, tt.client, timeout, tt.body)

			if rec.Code != tt.wantCode {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.client.calls != tt.wantCalls {
				t.Errorf("model calls = %d, want %d", tt.client.calls, tt.wantCalls)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := rec.Header().Get("X-Request-ID"); len(got) != 12 {
				t.Errorf("X-Request-ID = %q, want 12 hex characters", got)
			}
		})
	}
}

func TestAskSuccessBody(t *testing.T) {
	rec := post(t, &fakeClient{replies: []string{validReply}}, 5*time.Second, `{"question": "What is a vector?"}`)

	var got askResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v (body: %s)", err, rec.Body)
	}
	if got.Answer != "A vector is a list of numbers." || got.Confidence != "high" || got.Sources == nil || len(got.Sources) != 0 {
		t.Errorf("unexpected response: %+v", got)
	}
}

func TestAskErrorBody(t *testing.T) {
	rec := post(t, &fakeClient{}, 5*time.Second, `{"question": ""}`)

	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("error response is not JSON: %v (body: %s)", err, rec.Body)
	}
	if got["error"] == "" {
		t.Errorf("error field is empty: %v", got)
	}
}

func TestParseAnswer(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr bool
	}{
		{"valid", validReply, false},
		{"valid with a source", `{"answer":"x","sources":["a#1"],"confidence":"low"}`, false},
		{"not JSON", `hello`, true},
		{"empty string", ``, true},
		{"empty answer", `{"answer":"  ","sources":[],"confidence":"high"}`, true},
		{"missing sources", `{"answer":"x","confidence":"high"}`, true},
		{"confidence outside the set", `{"answer":"x","sources":[],"confidence":"certain"}`, true},
		{"missing confidence", `{"answer":"x","sources":[]}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseAnswer(tt.content)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseAnswer(%q) error = %v, wantErr %v", tt.content, err, tt.wantErr)
			}
		})
	}
}
