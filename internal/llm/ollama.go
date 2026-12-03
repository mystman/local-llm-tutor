package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/ollama/ollama/api"
)

// ErrUnavailable means the model server could not be reached.
var ErrUnavailable = errors.New("model server unavailable")

// Ollama is a Client backed by a local Ollama server.
type Ollama struct {
	client *api.Client
	model  string
}

// Compile-time check that Ollama satisfies Client.
var _ Client = (*Ollama)(nil)

// NewOllama builds a client for the given chat model. The server address comes
// from OLLAMA_HOST, or the default local address when it is unset. Nothing is
// sent over the network here.
func NewOllama(model string) (*Ollama, error) {
	c, err := api.ClientFromEnvironment()
	if err != nil {
		return nil, fmt.Errorf("ollama client: %w", err)
	}
	return &Ollama{client: c, model: model}, nil
}

// Answer sends the prompt as one user message and returns the model's reply.
// The schema goes into the request's format field; a nil schema means free text.
func (o *Ollama) Answer(ctx context.Context, prompt string, schema json.RawMessage) (Result, error) {
	stream := false // one complete reply instead of pieces
	req := &api.ChatRequest{
		Model:    o.model,
		Messages: []api.Message{{Role: "user", Content: prompt}},
		Stream:   &stream,
		Format:   schema,
		// Temperature 0, as the Ollama docs advise for structured output.
		Options: map[string]any{"temperature": 0},
		// Think is left unset (the model's default). Whether to turn it off is
		// open: it would shorten answers, and its effect on quality is unmeasured.
	}

	start := time.Now()
	var reply api.ChatResponse
	err := o.client.Chat(ctx, req, func(r api.ChatResponse) error {
		reply = r
		return nil
	})
	if err != nil {
		// A refused connection means the server is not running. A deadline
		// error stays wrapped, so errors.Is(err, context.DeadlineExceeded)
		// still works for the caller (not yet tested against the real client).
		if errors.Is(err, syscall.ECONNREFUSED) {
			return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return Result{}, fmt.Errorf("ollama chat: %w", err)
	}

	return Result{
		Answer:   reply.Message.Content,
		Model:    o.model,
		Duration: time.Since(start),
	}, nil
}
