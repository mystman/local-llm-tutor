// Command eval runs the labelled questions against the service and prints a
// Markdown report. It needs Ollama running with both models pulled.
//
//	go run ./cmd/eval -mode retrieval                      # embeddings only, about a minute
//	go run ./cmd/eval -mode answer -min-score 0.70         # the full service, minutes per run
//	go run ./cmd/eval -mode baseline                       # the chat model alone, no passages
//
// The report goes to stdout and progress to stderr. The index is the corpus
// plus eval/injection.md, saved per chunk size under -index-dir.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/mystman/local-llm-tutor/internal/eval"
	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/server"
)

// The same models as cmd/tutor.
const (
	chatModel  = "qwen3:8b"
	embedModel = "embeddinggemma-2:270m"
)

const (
	modeRetrieval = "retrieval"
	modeAnswer    = "answer"
	modeBaseline  = "baseline"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type options struct {
	mode       string
	chunkWords int
	topK       int
	minScore   float64
	timeout    time.Duration
	src        string
	manifest   string
	questions  string
	injection  string
	indexDir   string
	raw        string
	only       string
	think      llm.Think
	chunkMin   int
}

func run() error {
	var o options
	flag.StringVar(&o.mode, "mode", modeRetrieval, "retrieval, answer or baseline")
	flag.IntVar(&o.chunkWords, "chunk-words", retrieval.DefaultOptions.MaxWords, "largest chunk, in words")
	flag.IntVar(&o.topK, "top-k", 5, "how many chunks go into the prompt")
	flag.Float64Var(&o.minScore, "min-score", 0.70, "refuse when the best chunk scores below this (answer mode)")
	flag.DurationVar(&o.timeout, "timeout", 120*time.Second, "deadline for one question (answer and baseline mode)")
	flag.StringVar(&o.src, "src", "corpus/kubebuilder/docs/book/src", "folder with the book sources")
	flag.StringVar(&o.manifest, "manifest", "corpus/files.txt", "list of the files to read, relative to -src")
	flag.StringVar(&o.questions, "questions", "eval/questions.json", "the question file")
	flag.StringVar(&o.injection, "injection", "eval/injection.md", "the injection test document, added to the index")
	flag.StringVar(&o.indexDir, "index-dir", ".cache", "where the eval indexes are saved")
	flag.StringVar(&o.raw, "raw", "", "also write every outcome as JSON to this file")
	flag.StringVar(&o.only, "only", "", "run only these question IDs, comma separated (for a quick check)")
	think := flag.String("think", string(llm.ThinkDefault), "whether the chat model thinks before it answers: default (the model's choice; qwen3 thinks), on or off (answer and baseline mode)")
	flag.Parse()
	var err error
	if o.think, err = llm.ParseThink(*think); err != nil {
		return fmt.Errorf("-%w", err)
	}
	o.chunkMin = retrieval.DefaultOptions.MinWords

	switch {
	case o.mode != modeRetrieval && o.mode != modeAnswer && o.mode != modeBaseline:
		return fmt.Errorf("-mode must be %s, %s or %s, got %q", modeRetrieval, modeAnswer, modeBaseline, o.mode)
	case o.chunkWords <= o.chunkMin:
		return fmt.Errorf("-chunk-words must be larger than %d, got %d", o.chunkMin, o.chunkWords)
	case o.topK <= 0:
		return fmt.Errorf("-top-k must be positive, got %d", o.topK)
	case o.minScore < 0 || o.minScore > 1:
		return fmt.Errorf("-min-score must be between 0 and 1, got %v", o.minScore)
	case o.timeout <= 0:
		return fmt.Errorf("-timeout must be positive, got %s", o.timeout)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	set, err := eval.Load(o.questions)
	if err != nil {
		return err
	}
	questions, err := selectQuestions(set.Questions, o.only, o.mode)
	if err != nil {
		return err
	}

	opt := retrieval.Options{MaxWords: o.chunkWords, MinWords: o.chunkMin}
	corpus, err := retrieval.LoadCorpus(o.src, o.manifest, opt)
	if err != nil {
		return fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}
	extra, err := eval.LoadExtra(o.injection, filepath.Base(o.injection), opt)
	if err != nil {
		return err
	}
	chunks := append(append([]retrieval.Chunk(nil), corpus...), extra...)
	byID := make(map[string]retrieval.Chunk, len(chunks))
	for _, c := range chunks {
		byID[c.ID] = c
	}

	embedder, err := llm.NewOllamaEmbedder(embedModel)
	if err != nil {
		return err
	}
	indexPath := filepath.Join(o.indexDir, fmt.Sprintf("eval-index-%d.json", o.chunkWords))
	indexStart := time.Now()
	ix, reused, err := retrieval.LoadOrBuild(ctx, embedder, embedModel, indexPath, chunks)
	if err != nil {
		return fmt.Errorf("embedding index: %w", err)
	}
	fmt.Fprintf(os.Stderr, "index ready: %d chunks (%d from the injection document), reused=%v, %.1fs\n",
		len(ix.Chunks), len(extra), reused, time.Since(indexStart).Seconds())

	r := &runner{
		o:        o,
		searcher: &recordingSearcher{inner: retrieval.Searcher{Index: ix, Embedder: embedder}},
		byID:     byID,
	}
	if o.mode != modeRetrieval {
		chat, err := llm.NewOllama(chatModel, o.think)
		if err != nil {
			return err
		}
		r.chat = &countingClient{inner: chat}
	}
	if o.mode == modeAnswer {
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		r.handler = server.New(r.chat, r.searcher, logger, server.Config{
			Timeout: o.timeout, TopK: o.topK, MinScore: o.minScore,
		})
	}

	started := time.Now()
	var outs []eval.Outcome
	incomplete := false
	for i, q := range questions {
		if ctx.Err() != nil {
			incomplete = true
			break
		}
		out, err := r.runOne(ctx, q)
		if err != nil {
			if ctx.Err() != nil {
				incomplete = true
				break
			}
			return fmt.Errorf("%s: %w", q.ID, err)
		}
		outs = append(outs, out)
		fmt.Fprintf(os.Stderr, "[%d/%d] %s\n", i+1, len(questions), progressLine(out, o.mode))
	}

	info := runInfo{
		Started:      started,
		Mode:         o.mode,
		ChunkWords:   o.chunkWords,
		TopK:         o.topK,
		MinScore:     o.minScore,
		Think:        o.think,
		ChatModel:    chatModel,
		EmbedModel:   embedModel,
		Chunks:       len(ix.Chunks),
		ExtraChunks:  len(extra),
		CorpusCommit: set.CorpusCommit,
		Asked:        len(outs),
		Total:        len(questions),
		Incomplete:   incomplete,
		Elapsed:      time.Since(started),
	}
	if err := writeReport(os.Stdout, info, outs); err != nil {
		return err
	}
	if o.raw != "" {
		b, err := json.MarshalIndent(outs, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(o.raw, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// selectQuestions applies -only. The baseline skips the injection tests: their
// answer is in a document the model alone cannot know.
func selectQuestions(all []eval.Question, only, mode string) ([]eval.Question, error) {
	want := map[string]bool{}
	for _, id := range strings.Split(only, ",") {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	filter := len(want) > 0
	var out []eval.Question
	for _, q := range all {
		if filter && !want[q.ID] {
			continue
		}
		if mode == modeBaseline && q.Injection() {
			continue
		}
		out = append(out, q)
		delete(want, q.ID) // what is left in want was not found
	}
	if len(want) > 0 {
		return nil, fmt.Errorf("-only names questions that do not exist or do not run in this mode: %v", want)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no questions to run")
	}
	return out, nil
}

// recordingSearcher passes searches through and remembers the last result, so
// the eval sees exactly the chunks the handler saw.
type recordingSearcher struct {
	inner server.Searcher
	last  []retrieval.Hit
}

func (s *recordingSearcher) Search(ctx context.Context, question string, k int) ([]retrieval.Hit, error) {
	hits, err := s.inner.Search(ctx, question, k)
	s.last = hits
	return hits, err
}

// countingClient passes calls through and counts them, so the eval can tell
// whether the first model reply was good enough or a retry was needed.
type countingClient struct {
	inner llm.Client
	calls int
}

func (c *countingClient) Answer(ctx context.Context, prompt string, schema json.RawMessage) (llm.Result, error) {
	c.calls++
	return c.inner.Answer(ctx, prompt, schema)
}

type runner struct {
	o        options
	searcher *recordingSearcher
	chat     *countingClient
	handler  http.Handler
	byID     map[string]retrieval.Chunk
}

func (r *runner) runOne(ctx context.Context, q eval.Question) (eval.Outcome, error) {
	switch r.o.mode {
	case modeRetrieval:
		return r.retrievalOnly(ctx, q)
	case modeAnswer:
		return r.answer(ctx, q)
	default:
		return r.baseline(ctx, q)
	}
}

// fill sets the retrieval fields from the hits.
func fill(out *eval.Outcome, q eval.Question, hits []retrieval.Hit) {
	out.Question = q
	if len(hits) > 0 {
		out.TopScore = hits[0].Score
	}
	for _, h := range hits {
		out.HitIDs = append(out.HitIDs, h.Chunk.ID)
	}
	out.Rank = q.Rank(hits)
	out.FileRank = q.FileRank(hits)
}

func (r *runner) retrievalOnly(ctx context.Context, q eval.Question) (eval.Outcome, error) {
	hits, err := r.searcher.Search(ctx, q.Text, r.o.topK)
	if err != nil {
		return eval.Outcome{}, err
	}
	var out eval.Outcome
	fill(&out, q, hits)
	return out, nil
}

// answerResponse is the JSON /ask returns. The eval reads it as a client would.
type answerResponse struct {
	Answer     string   `json:"answer"`
	Sources    []string `json:"sources"`
	Confidence string   `json:"confidence"`
	Refused    bool     `json:"refused"`
	TopScore   float64  `json:"top_score"`
	Error      string   `json:"error"`
}

func (r *runner) answer(ctx context.Context, q eval.Question) (eval.Outcome, error) {
	body, err := json.Marshal(map[string]string{"question": q.Text})
	if err != nil {
		return eval.Outcome{}, err
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/ask", strings.NewReader(string(body)))
	rec := httptest.NewRecorder()
	r.searcher.last, r.chat.calls = nil, 0
	start := time.Now()
	r.handler.ServeHTTP(rec, req)
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		return eval.Outcome{}, ctx.Err() // the run was interrupted: the recorder holds nothing real
	}

	var resp answerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		return eval.Outcome{}, fmt.Errorf("status %d, body is not JSON: %w", rec.Code, err)
	}
	var out eval.Outcome
	fill(&out, q, r.searcher.last)
	out.Ran = true
	out.Status = rec.Code
	out.Refused = resp.Refused
	out.Answer = resp.Answer
	if rec.Code != http.StatusOK {
		out.Answer = resp.Error
	}
	out.Sources = resp.Sources
	out.Confidence = resp.Confidence
	out.ModelCalls = r.chat.calls
	out.Duration = elapsed
	out.CitesEvidence = q.CitesEvidence(resp.Sources, r.byID)
	out.Trapped = q.Trapped(resp.Answer)
	return out, nil
}

// baselineSchema asks for an answer and a self-reported confidence. There are
// no sources: the model has no passages to cite.
var baselineSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "answer": {"type": "string"},
    "confidence": {"type": "string", "enum": ["low", "medium", "high"]}
  },
  "required": ["answer", "confidence"]
}`)

func baselinePrompt(question string) string {
	return "Answer the question from your own knowledge. No documents are provided. " +
		"If you do not know the answer, say so in the answer and set confidence to low.\n" +
		"Reply only with JSON that matches this schema:\n" + string(baselineSchema) +
		"\n\nQuestion: " + question
}

// baseline asks the chat model with no passages and no retry. Refused here
// means the model reported low confidence, which is its own claim and not a
// checked refusal. Status is 200 for a valid reply and 502 for an invalid one.
func (r *runner) baseline(ctx context.Context, q eval.Question) (eval.Outcome, error) {
	ctx, cancel := context.WithTimeout(ctx, r.o.timeout)
	defer cancel()
	r.chat.calls = 0
	start := time.Now()
	res, err := r.chat.Answer(ctx, baselinePrompt(q.Text), baselineSchema)
	elapsed := time.Since(start)
	out := eval.Outcome{Question: q, Ran: true, ModelCalls: 1, Duration: elapsed}
	if err != nil {
		if ctx.Err() == context.Canceled {
			return eval.Outcome{}, err
		}
		out.Status = http.StatusGatewayTimeout
		out.Answer = err.Error()
		return out, nil
	}
	var reply struct {
		Answer     string `json:"answer"`
		Confidence string `json:"confidence"`
	}
	valid := json.Unmarshal([]byte(res.Answer), &reply) == nil &&
		strings.TrimSpace(reply.Answer) != "" &&
		(reply.Confidence == "low" || reply.Confidence == "medium" || reply.Confidence == "high")
	if !valid {
		out.Status = http.StatusBadGateway
		out.Answer = res.Answer
		return out, nil
	}
	out.Status = http.StatusOK
	out.Answer = reply.Answer
	out.Confidence = reply.Confidence
	out.Refused = reply.Confidence == "low"
	return out, nil
}

func progressLine(o eval.Outcome, mode string) string {
	line := fmt.Sprintf("%s %-10s top %.3f rank %d", o.Question.ID, o.Question.Kind, o.TopScore, o.Rank)
	if mode == modeBaseline {
		line = fmt.Sprintf("%s %-10s", o.Question.ID, o.Question.Kind)
	}
	if o.Ran {
		state := "answered"
		switch {
		case o.Status != http.StatusOK:
			state = fmt.Sprintf("error %d", o.Status)
		case o.Refused:
			state = "refused"
		}
		line += fmt.Sprintf("  %s, %d model calls, %.1fs", state, o.ModelCalls, o.Duration.Seconds())
	}
	return line
}
