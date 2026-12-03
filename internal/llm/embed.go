package llm

import (
	"context"
	"errors"
	"fmt"
	"syscall"

	"github.com/ollama/ollama/api"
)

// Embedder turns texts into vectors. The result has one vector per input text,
// in the same order. Texts and questions must go through the same model.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// OllamaEmbedder is an Embedder backed by a local Ollama server.
type OllamaEmbedder struct {
	client *api.Client
	model  string
}

// Compile-time check that OllamaEmbedder satisfies Embedder.
var _ Embedder = (*OllamaEmbedder)(nil)

// NewOllamaEmbedder builds a client for the given embedding model. The server
// address comes from OLLAMA_HOST, or the default local address when it is
// unset. Nothing is sent over the network here.
func NewOllamaEmbedder(model string) (*OllamaEmbedder, error) {
	c, err := api.ClientFromEnvironment()
	if err != nil {
		return nil, fmt.Errorf("ollama client: %w", err)
	}
	return &OllamaEmbedder{client: c, model: model}, nil
}

// Model returns the model name, which an index records next to its vectors.
func (e *OllamaEmbedder) Model() string { return e.model }

// Embed sends all texts in one request. Truncation is switched off, so a text
// longer than the model's window is an error and not silently cut.
func (e *OllamaEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	truncate := false
	resp, err := e.client.Embed(ctx, &api.EmbedRequest{
		Model:    e.model,
		Input:    texts,
		Truncate: &truncate,
	})
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return nil, fmt.Errorf("ollama embed: %w", err)
	}
	if len(resp.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama embed: got %d vectors for %d texts", len(resp.Embeddings), len(texts))
	}
	return resp.Embeddings, nil
}
