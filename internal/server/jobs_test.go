package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// gateClient answers validReply once gate is closed, so a test can see a job
// while it is still running.
type gateClient struct{ gate chan struct{} }

func (g gateClient) Answer(ctx context.Context, prompt string, schema json.RawMessage) (llm.Result, error) {
	select {
	case <-g.gate:
		return llm.Result{Answer: validReply, Model: "fake"}, nil
	case <-ctx.Done():
		return llm.Result{}, ctx.Err()
	}
}

// tenantSearcher records the tenant in the context of the search.
type tenantSearcher struct{ got chan string }

func (s tenantSearcher) Search(ctx context.Context, question string, k int) ([]retrieval.Hit, error) {
	id, _ := tenant.From(ctx)
	s.got <- id
	return goodHits(), nil
}

// jobReply is a job as a client reads it.
type jobReply struct {
	ID     string          `json:"id"`
	State  string          `json:"state"`
	Result json.RawMessage `json:"result"`
}

func jobHandler(client llm.Client, searcher Searcher) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(client, searcher, logger, Config{Timeout: 5 * time.Second, TopK: testTopK, MinScore: testMinScore})
}

func send(t *testing.T, h http.Handler, req *http.Request) (*httptest.ResponseRecorder, jobReply) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var j jobReply
	if rec.Code == http.StatusOK || rec.Code == http.StatusAccepted {
		if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
	}
	return rec, j
}

func startJob(t *testing.T, h http.Handler) jobReply {
	t.Helper()
	rec, j := send(t, h, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(questionBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /jobs: status %d, want 202; body %s", rec.Code, rec.Body)
	}
	if got, want := rec.Header().Get("Location"), "/jobs/"+j.ID; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
	return j
}

// waitForJob asks for the job until it has finished.
func waitForJob(t *testing.T, h http.Handler, id string) jobReply {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec, j := send(t, h, httptest.NewRequest(http.MethodGet, "/jobs/"+id, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /jobs/%s: status %d, want 200", id, rec.Code)
		}
		if j.State != jobRunning {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s still running after 2 s", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestJobAnswersInTheBackground(t *testing.T) {
	gate := make(chan struct{})
	h := jobHandler(gateClient{gate}, &fakeSearcher{hits: goodHits()})

	j := startJob(t, h)
	if j.State != jobRunning {
		t.Errorf("state after POST = %q, want running", j.State)
	}
	if _, j := send(t, h, httptest.NewRequest(http.MethodGet, "/jobs/"+j.ID, nil)); j.State != jobRunning {
		t.Errorf("state before the model answers = %q, want running", j.State)
	}

	close(gate)
	j = waitForJob(t, h, j.ID)
	if j.State != jobDone {
		t.Fatalf("state = %q, want done; result %s", j.State, j.Result)
	}
	var ans askResponse
	if err := json.Unmarshal(j.Result, &ans); err != nil {
		t.Fatal(err)
	}
	if ans.Refused || len(ans.Sources) != 1 || ans.Sources[0] != "a.md#controller" {
		t.Errorf("result = %+v, want the answer citing a.md#controller", ans)
	}
}

func TestJobFailsWhenTheModelIsUnavailable(t *testing.T) {
	h := jobHandler(&fakeClient{err: llm.ErrUnavailable}, &fakeSearcher{hits: goodHits()})

	j := waitForJob(t, h, startJob(t, h).ID)
	if j.State != jobFailed {
		t.Fatalf("state = %q, want failed", j.State)
	}
	if got, want := string(j.Result), `{"error":"the model server is not reachable"}`; got != want {
		t.Errorf("result = %s, want %s", got, want)
	}
}

// The tenant must reach the search: with -store pg the search fails without one.
func TestJobKeepsTheTenant(t *testing.T) {
	got := make(chan string, 1)
	h := jobHandler(&fakeClient{replies: []string{validReply}}, tenantSearcher{got})

	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(questionBody))
	req = req.WithContext(tenant.With(req.Context(), "tenant-a"))
	if rec, _ := send(t, h, req); rec.Code != http.StatusAccepted {
		t.Fatalf("POST /jobs: status %d, want 202", rec.Code)
	}
	select {
	case id := <-got:
		if id != "tenant-a" {
			t.Errorf("tenant in the search = %q, want tenant-a", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the job did not search within 2 s")
	}
}

func TestJobRejectsABadQuestionAtOnce(t *testing.T) {
	h := jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()})
	rec, _ := send(t, h, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{"question": " "}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
}

func TestJobUnknownID(t *testing.T) {
	h := jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()})
	rec, _ := send(t, h, httptest.NewRequest(http.MethodGet, "/jobs/nosuchjob", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
}

func TestJobStoreDropsFinishedJobsAfterTheTTL(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	now := t0
	st := newJobStore()
	st.now = func() time.Time { return now }

	st.add("finished", "")
	st.finish("finished", jobDone, "x")
	st.add("running", "")

	now = t0.Add(jobTTL)
	if _, ok := st.get("finished", ""); !ok {
		t.Error("finished job gone at exactly the TTL, want it kept")
	}
	now = t0.Add(jobTTL + time.Second)
	if _, ok := st.get("finished", ""); ok {
		t.Error("finished job still there after the TTL, want it gone")
	}
	if _, ok := st.get("running", ""); !ok {
		t.Error("running job gone, want it kept")
	}
}

// With -store pg a job belongs to the tenant that started it. Another tenant
// gets 404, the same as for a job that does not exist.
func TestJobIsHiddenFromOtherTenants(t *testing.T) {
	h := jobHandler(&fakeClient{replies: []string{validReply}}, &fakeSearcher{hits: goodHits()})
	as := func(req *http.Request, tenantID string) *http.Request {
		return req.WithContext(tenant.With(req.Context(), tenantID))
	}

	rec, j := send(t, h, as(httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(questionBody)), "tenant-a"))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /jobs: status %d, want 202", rec.Code)
	}
	if rec, _ := send(t, h, as(httptest.NewRequest(http.MethodGet, "/jobs/"+j.ID, nil), "tenant-b")); rec.Code != http.StatusNotFound {
		t.Errorf("GET as tenant-b: status %d, want 404", rec.Code)
	}
	if rec, _ := send(t, h, as(httptest.NewRequest(http.MethodGet, "/jobs/"+j.ID, nil), "tenant-a")); rec.Code != http.StatusOK {
		t.Errorf("GET as tenant-a: status %d, want 200", rec.Code)
	}
}
