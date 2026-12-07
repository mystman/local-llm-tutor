package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// jobTTL is how long a finished job can still be fetched. A starting value,
// not tuned.
const jobTTL = 10 * time.Minute

// Job states.
const (
	jobRunning = "running"
	jobDone    = "done"   // an answer or a refusal, as /ask returns it with 200
	jobFailed  = "failed" // the search or the model call failed
)

// jobResponse is what POST /jobs and GET /jobs/{id} return.
type jobResponse struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Result is set once the job has finished: the body /ask would have
	// returned, an answer or a refusal when done, {"error": "..."} when failed.
	Result any `json:"result,omitempty"`
}

// job is one question answered in the background.
type job struct {
	tenant   string // who started it; "" without tenants
	state    string
	result   any
	finished time.Time
}

// jobStore keeps the jobs in memory, so they are lost when the service stops.
// There is no limit on how many run at once: Ollama answers one after the
// other anyway.
type jobStore struct {
	mu   sync.Mutex
	jobs map[string]*job
	now  func() time.Time // time.Now; tests replace it
}

func newJobStore() *jobStore {
	return &jobStore{jobs: map[string]*job{}, now: time.Now}
}

func (st *jobStore) add(id, tenantID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sweep()
	st.jobs[id] = &job{tenant: tenantID, state: jobRunning}
}

func (st *jobStore) finish(id, state string, result any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if j, ok := st.jobs[id]; ok {
		j.state, j.result, j.finished = state, result, st.now()
	}
}

// get returns a copy of the job; false when there is none, it belongs to
// another tenant, or it finished more than jobTTL ago. Another tenant's job
// looks the same as a missing one, so its ID gives nothing away.
func (st *jobStore) get(id, tenantID string) (job, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sweep()
	j, ok := st.jobs[id]
	if !ok || j.tenant != tenantID {
		return job{}, false
	}
	return *j, true
}

// sweep deletes the jobs that finished more than jobTTL ago. Running jobs
// stay: the request deadline ends them. The caller holds mu.
func (st *jobStore) sweep() {
	now := st.now()
	for id, j := range st.jobs {
		if j.state != jobRunning && now.Sub(j.finished) > jobTTL {
			delete(st.jobs, id)
		}
	}
}

// handleCreateJob starts answering a question in the background and returns
// at once. The job runs the same steps as /ask, with the same deadline.
//
//	202  the job has started; the Location header and GET /jobs/{id} give its state
//	400  empty, oversized or malformed question
func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	id := newRequestID() // also the job ID, so the log lines of the job carry it
	w.Header().Set("X-Request-ID", id)
	log := s.logger.With("request_id", id)
	log.Info("job request received", "remote", r.RemoteAddr)

	question, ok := readQuestion(w, r, log)
	if !ok {
		return
	}

	tenantID, _ := tenant.From(r.Context())
	s.jobs.add(id, tenantID)
	// The job outlives the request. WithoutCancel keeps the request's values,
	// such as the tenant, but does not end when the request does.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), s.cfg.Timeout)
	go func() {
		defer cancel()
		status, body := s.answer(ctx, log, question)
		state := jobDone
		if status != http.StatusOK {
			state = jobFailed
		}
		s.jobs.finish(id, state, body)
		log.Info("job finished", "state", state)
	}()

	w.Header().Set("Location", "/jobs/"+id)
	writeJSON(w, http.StatusAccepted, jobResponse{ID: id, State: jobRunning})
}

// handleGetJob returns the state of a job, and its result once it has finished.
//
//	200  the job, running or finished
//	404  no such job, another tenant's job, or one that finished more than jobTTL ago
func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tenantID, _ := tenant.From(r.Context())
	j, ok := s.jobs.get(id, tenantID)
	if !ok {
		writeError(w, http.StatusNotFound, "no such job")
		return
	}
	writeJSON(w, http.StatusOK, jobResponse{ID: id, State: j.state, Result: j.result})
}
