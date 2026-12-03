package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mystman/local-llm-tutor/internal/llm"
)

// Limits for one request. Starting values, not tuned.
const (
	maxBodyBytes     = 8 << 10 // largest request body read at all
	maxQuestionRunes = 1000    // longest accepted question, in characters
	maxAttempts      = 2       // one call plus one retry on an invalid reply
)

// answerSchema is the output format of an answer. It goes to the model in the
// format field and in the prompt, as Ollama's docs advise. A schema fixes the
// shape only, so parseAnswer still checks the reply.
var answerSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "answer": {"type": "string"},
    "sources": {"type": "array", "items": {"type": "string"}},
    "confidence": {"type": "string", "enum": ["low", "medium", "high"]}
  },
  "required": ["answer", "sources", "confidence"]
}`)

type askRequest struct {
	Question string `json:"question"`
}

type askResponse struct {
	Answer     string   `json:"answer"`
	Sources    []string `json:"sources"` // empty until retrieval is added
	Confidence string   `json:"confidence"`
}

// handleAsk answers one question. One deadline covers the model call and its
// retry together.
//
//	400  empty, oversized or malformed question
//	502  the model replied, but never with a valid answer; or another model error
//	503  the Ollama server cannot be reached
//	504  the deadline passed before the model finished
func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := newRequestID()
	w.Header().Set("X-Request-ID", id) // the caller can quote it
	log := s.logger.With("request_id", id)
	log.Info("request received", "remote", r.RemoteAddr)

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req askRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		reject(w, log, `request body must be JSON like {"question": "..."}`)
		return
	}

	question := strings.TrimSpace(req.Question)
	switch {
	case question == "":
		reject(w, log, "question is empty")
		return
	case utf8.RuneCountInString(question) > maxQuestionRunes:
		reject(w, log, fmt.Sprintf("question is longer than %d characters", maxQuestionRunes))
		return
	}

	prompt := buildPrompt(question)
	log.Info("question accepted", "question_chars", utf8.RuneCountInString(question), "prompt_bytes", len(prompt))
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()

	var (
		res      llm.Result
		ans      askResponse
		parseErr error
		attempts int
	)
	for attempts < maxAttempts {
		attempts++
		log.Info("waiting for the model", "attempt", attempts, "timeout", s.timeout.String())
		var err error
		res, err = s.client.Answer(ctx, prompt, answerSchema)
		if err != nil {
			modelError(w, log, err, len(prompt), attempts)
			return
		}
		log.Info("model replied", "attempt", attempts, "model", res.Model, "duration_ms", res.Duration.Milliseconds())
		ans, parseErr = parseAnswer(res.Answer)
		if parseErr == nil {
			break
		}
		if attempts < maxAttempts {
			log.Warn("reply failed validation, retrying", "attempt", attempts, "error", parseErr)
		}
	}

	log = log.With(
		"model", res.Model,
		"prompt_bytes", len(prompt),
		"duration_ms", res.Duration.Milliseconds(), // the last call only
		"total_ms", time.Since(start).Milliseconds(),
		"attempts", attempts,
	)
	if parseErr != nil {
		log.Warn("reply failed validation", "error", parseErr)
		writeError(w, http.StatusBadGateway, "the model did not return a valid answer")
		return
	}
	log.Info("answered")
	writeJSON(w, http.StatusOK, ans)
}

// reject logs and answers a request that is wrong before any model call.
func reject(w http.ResponseWriter, log *slog.Logger, msg string) {
	log.Warn("request rejected", "reason", msg)
	writeError(w, http.StatusBadRequest, msg)
}

// modelError turns a failed model call into an HTTP answer.
func modelError(w http.ResponseWriter, log *slog.Logger, err error, promptBytes, attempts int) {
	log = log.With("prompt_bytes", promptBytes, "attempts", attempts, "error", err)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		log.Warn("model call timed out")
		writeError(w, http.StatusGatewayTimeout, "the model took too long")
	case errors.Is(err, context.Canceled):
		log.Info("client left, model call cancelled") // nobody to answer
	case errors.Is(err, llm.ErrUnavailable):
		log.Warn("model server unavailable")
		writeError(w, http.StatusServiceUnavailable, "the model server is not reachable")
	default:
		log.Error("model call failed")
		writeError(w, http.StatusBadGateway, "the model call failed")
	}
}

// newRequestID returns a short random ID that ties all log lines of one
// request together. It is a request ID, not a distributed trace ID.
func newRequestID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func buildPrompt(question string) string {
	return "Answer the question below in plain language. " +
		"Reply only with JSON that matches this schema, and leave sources as an empty list:\n" +
		string(answerSchema) + "\n\nQuestion: " + question
}

// parseAnswer checks the model's reply itself: the schema is no proof.
func parseAnswer(content string) (askResponse, error) {
	var a askResponse
	if err := json.Unmarshal([]byte(content), &a); err != nil {
		return askResponse{}, fmt.Errorf("not valid JSON: %w", err)
	}
	if strings.TrimSpace(a.Answer) == "" {
		return askResponse{}, errors.New("answer is empty")
	}
	if a.Sources == nil {
		return askResponse{}, errors.New("sources is missing")
	}
	switch a.Confidence {
	case "low", "medium", "high":
	default:
		return askResponse{}, fmt.Errorf("confidence %q is not low, medium or high", a.Confidence)
	}
	return a, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
