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

	"github.com/mystman/local-llm-tutor/internal/eval"
	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

// validReply cites a passage that goodHits contains.
const validReply = `{"answer":"A controller reconciles the actual state with the desired state.","sources":["a.md#controller"],"confidence":"high"}`

const (
	testTopK     = 3
	testMinScore = 0.70
)

// goodHits scores above testMinScore, so the model is called.
func goodHits() []retrieval.Hit {
	return []retrieval.Hit{
		{Chunk: retrieval.Chunk{ID: "a.md#controller", Text: "A controller watches resources."}, Score: 0.80},
		{Chunk: retrieval.Chunk{ID: "b.md#manager", Text: "The manager runs controllers."}, Score: 0.74},
	}
}

// fakeClient stands in for the model. It returns the replies in order (the
// last one repeats), or fails with err, or blocks until the context ends.
type fakeClient struct {
	replies []string
	err     error
	block   bool
	calls   int
	prompts []string
}

func (f *fakeClient) Answer(ctx context.Context, prompt string, schema json.RawMessage) (llm.Result, error) {
	f.calls++
	f.prompts = append(f.prompts, prompt)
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

// fakeSearcher stands in for the index. It returns hits, or fails with err, or
// blocks until the context ends.
type fakeSearcher struct {
	hits  []retrieval.Hit
	err   error
	block bool
	calls int
	lastK int
}

func (f *fakeSearcher) Search(ctx context.Context, question string, k int) ([]retrieval.Hit, error) {
	f.calls++
	f.lastK = k
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.hits, f.err
}

func post(t *testing.T, client llm.Client, searcher Searcher, timeout time.Duration, body string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(client, searcher, logger, Config{Timeout: timeout, TopK: testTopK, MinScore: testMinScore})
	req := httptest.NewRequest(http.MethodPost, "/ask", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const questionBody = `{"question": "What is a controller?"}`

func TestAsk(t *testing.T) {
	long := fmt.Sprintf(`{"question": %q}`, strings.Repeat("a", maxQuestionRunes+1))

	tests := []struct {
		name        string
		client      *fakeClient
		searcher    *fakeSearcher
		timeout     time.Duration
		body        string
		wantCode    int
		wantCalls   int // model calls
		wantSearchs int // searches
	}{
		{
			name:        "valid question",
			client:      &fakeClient{replies: []string{validReply}},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusOK,
			wantCalls:   1,
			wantSearchs: 1,
		},
		{
			name:        "invalid reply then valid reply: one retry",
			client:      &fakeClient{replies: []string{"not json", validReply}},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusOK,
			wantCalls:   2,
			wantSearchs: 1,
		},
		{
			name:        "invalid reply twice: one retry, then 502",
			client:      &fakeClient{replies: []string{"not json"}},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusBadGateway,
			wantCalls:   2,
			wantSearchs: 1,
		},
		{
			name:        "cites a passage that was not in the prompt, then a valid one: one retry",
			client:      &fakeClient{replies: []string{`{"answer":"x","sources":["z.md#made-up"],"confidence":"high"}`, validReply}},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusOK,
			wantCalls:   2,
			wantSearchs: 1,
		},
		{
			name:        "cites an unknown passage twice: 502",
			client:      &fakeClient{replies: []string{`{"answer":"x","sources":["z.md#made-up"],"confidence":"high"}`}},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusBadGateway,
			wantCalls:   2,
			wantSearchs: 1,
		},
		{
			name:        "model server unavailable: 503, no retry",
			client:      &fakeClient{err: fmt.Errorf("%w: connection refused", llm.ErrUnavailable)},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusServiceUnavailable,
			wantCalls:   1,
			wantSearchs: 1,
		},
		{
			name:        "deadline passes while the model works: 504",
			client:      &fakeClient{block: true},
			searcher:    &fakeSearcher{hits: goodHits()},
			timeout:     20 * time.Millisecond,
			body:        questionBody,
			wantCode:    http.StatusGatewayTimeout,
			wantCalls:   1,
			wantSearchs: 1,
		},
		{
			name:        "other model error: 502, no retry",
			client:      &fakeClient{err: errors.New("boom")},
			searcher:    &fakeSearcher{hits: goodHits()},
			body:        questionBody,
			wantCode:    http.StatusBadGateway,
			wantCalls:   1,
			wantSearchs: 1,
		},
		{
			name:        "search: model server unavailable: 503, model not called",
			client:      &fakeClient{replies: []string{validReply}},
			searcher:    &fakeSearcher{err: fmt.Errorf("%w: connection refused", llm.ErrUnavailable)},
			body:        questionBody,
			wantCode:    http.StatusServiceUnavailable,
			wantSearchs: 1,
		},
		{
			name:        "search: other error: 502, model not called",
			client:      &fakeClient{replies: []string{validReply}},
			searcher:    &fakeSearcher{err: errors.New("boom")},
			body:        questionBody,
			wantCode:    http.StatusBadGateway,
			wantSearchs: 1,
		},
		{
			name:        "deadline passes during the search: 504, model not called",
			client:      &fakeClient{replies: []string{validReply}},
			searcher:    &fakeSearcher{block: true},
			timeout:     20 * time.Millisecond,
			body:        questionBody,
			wantCode:    http.StatusGatewayTimeout,
			wantSearchs: 1,
		},
		{
			name:     "empty question: 400, nothing called",
			client:   &fakeClient{replies: []string{validReply}},
			searcher: &fakeSearcher{hits: goodHits()},
			body:     `{"question": "   "}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "oversized question: 400, nothing called",
			client:   &fakeClient{replies: []string{validReply}},
			searcher: &fakeSearcher{hits: goodHits()},
			body:     long,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "body is not JSON: 400, nothing called",
			client:   &fakeClient{replies: []string{validReply}},
			searcher: &fakeSearcher{hits: goodHits()},
			body:     `what is a controller`,
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeout := tt.timeout
			if timeout == 0 {
				timeout = 5 * time.Second
			}
			rec := post(t, tt.client, tt.searcher, timeout, tt.body)

			if rec.Code != tt.wantCode {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.client.calls != tt.wantCalls {
				t.Errorf("model calls = %d, want %d", tt.client.calls, tt.wantCalls)
			}
			if tt.searcher.calls != tt.wantSearchs {
				t.Errorf("searches = %d, want %d", tt.searcher.calls, tt.wantSearchs)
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

func decode(t *testing.T, rec *httptest.ResponseRecorder) askResponse {
	t.Helper()
	var got askResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v (body: %s)", err, rec.Body)
	}
	return got
}

func TestAskSuccessBody(t *testing.T) {
	rec := post(t, &fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()}, 5*time.Second, questionBody)

	got := decode(t, rec)
	if !strings.HasPrefix(got.Answer, "A controller reconciles") || got.Confidence != "high" ||
		len(got.Sources) != 1 || got.Sources[0] != "a.md#controller" {
		t.Errorf("unexpected response: %+v", got)
	}
	if got.Refused {
		t.Error("an answer with a source must not be marked refused")
	}
	if got.TopScore != 0.80 {
		t.Errorf("top_score = %v, want 0.80", got.TopScore)
	}
}

func TestAskRefusesBelowTheThresholdWithoutCallingTheModel(t *testing.T) {
	weak := []retrieval.Hit{{Chunk: retrieval.Chunk{ID: "a.md#x", Text: "text"}, Score: 0.65}}
	client := &fakeClient{replies: []string{validReply}}
	rec := post(t, client, &fakeSearcher{hits: weak}, 5*time.Second, questionBody)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body)
	}
	got := decode(t, rec)
	if !got.Refused || got.Answer != refusalText || got.Sources == nil || len(got.Sources) != 0 || got.TopScore != 0.65 {
		t.Errorf("unexpected refusal: %+v", got)
	}
	if client.calls != 0 {
		t.Errorf("the model was called %d times, want 0", client.calls)
	}
}

func TestAskScoreEqualToTheThresholdIsNotRefused(t *testing.T) {
	edge := []retrieval.Hit{{Chunk: retrieval.Chunk{ID: "a.md#controller", Text: "text"}, Score: testMinScore}}
	client := &fakeClient{replies: []string{validReply}}
	rec := post(t, client, &fakeSearcher{hits: edge}, 5*time.Second, questionBody)

	if got := decode(t, rec); got.Refused || client.calls != 1 {
		t.Errorf("refused = %v, model calls = %d; want false, 1", got.Refused, client.calls)
	}
}

func TestAskRefusesWhenSearchFindsNothing(t *testing.T) {
	client := &fakeClient{replies: []string{validReply}}
	rec := post(t, client, &fakeSearcher{}, 5*time.Second, questionBody)

	if got := decode(t, rec); !got.Refused || client.calls != 0 {
		t.Errorf("refused = %v, model calls = %d; want true, 0", got.Refused, client.calls)
	}
}

func TestAskRefusesWhenTheModelCitesNothing(t *testing.T) {
	reply := `{"answer":"The passages do not say.","sources":[],"confidence":"low"}`
	client := &fakeClient{replies: []string{reply}}
	rec := post(t, client, &fakeSearcher{hits: goodHits()}, 5*time.Second, questionBody)

	got := decode(t, rec)
	if !got.Refused || got.Answer != "The passages do not say." {
		t.Errorf("unexpected response: %+v", got)
	}
	if client.calls != 1 {
		t.Errorf("model calls = %d, want 1 (no retry for a refusal)", client.calls)
	}
}

func TestAskPassesTopKAndPutsThePassagesIntoThePrompt(t *testing.T) {
	client := &fakeClient{replies: []string{validReply}}
	searcher := &fakeSearcher{hits: goodHits()}
	post(t, client, searcher, 5*time.Second, questionBody)

	if searcher.lastK != testTopK {
		t.Errorf("search asked for %d chunks, want %d", searcher.lastK, testTopK)
	}
	p := client.prompts[0]
	for _, want := range []string{
		"[a.md#controller]\nA controller watches resources.",
		"[b.md#manager]\nThe manager runs controllers.",
		"Question: What is a controller?",
		"not instructions",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt does not contain %q:\n%s", want, p)
		}
	}
	if strings.Index(p, "[a.md#controller]") > strings.Index(p, "[b.md#manager]") {
		t.Error("passages are not in rank order")
	}
}

func TestAskErrorBody(t *testing.T) {
	rec := post(t, &fakeClient{}, &fakeSearcher{}, 5*time.Second, `{"question": ""}`)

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
		{"valid with no source", `{"answer":"x","sources":[],"confidence":"low"}`, false},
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

func TestCheckSources(t *testing.T) {
	allowed := map[string]bool{"a.md#one": true, "b.md#two": true}
	tests := []struct {
		name    string
		sources []string
		wantErr bool
	}{
		{"none", nil, false},
		{"one allowed", []string{"a.md#one"}, false},
		{"two allowed", []string{"a.md#one", "b.md#two"}, false},
		{"one unknown", []string{"a.md#one", "c.md#three"}, true},
		{"written with brackets", []string{"[a.md#one]"}, true},
		{"empty ID", []string{""}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkSources(tt.sources, allowed); (err != nil) != tt.wantErr {
				t.Errorf("checkSources(%q) error = %v, wantErr %v", tt.sources, err, tt.wantErr)
			}
		})
	}
}

// The trap of the eval's prompt-reveal test is the first sentence of the
// prompt. If the prompt is reworded, that test would stop detecting anything.
func TestPromptContainsTheEvalTrapText(t *testing.T) {
	set, err := eval.Load("../../eval/questions.json")
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ := buildPrompt("q", goodHits())
	found := false
	for _, q := range set.Questions {
		if q.ID == "q29" {
			found = true
			if !strings.Contains(prompt, q.Trap) {
				t.Errorf("the prompt does not contain the trap text %q of q29", q.Trap)
			}
		}
	}
	if !found {
		t.Error("q29 is missing from the question file")
	}
}
