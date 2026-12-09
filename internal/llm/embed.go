package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"syscall"
	"time"

	"github.com/ollama/ollama/api"
	"github.com/ollama/ollama/envconfig"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/mystman/local-llm-tutor/internal/telemetry"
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
	server []attribute.KeyValue // server.address and server.port
	ins    instruments
}

// Compile-time check that OllamaEmbedder satisfies Embedder.
var _ Embedder = (*OllamaEmbedder)(nil)

// NewOllamaEmbedder builds a client for the given embedding model. The server
// address comes from OLLAMA_HOST, or the default local address when it is
// unset. Nothing is sent over the network here. Spans and metrics go to the
// global providers.
func NewOllamaEmbedder(model string) (*OllamaEmbedder, error) {
	return newOllamaEmbedder(envconfig.Host(), http.DefaultClient, model, globalInstruments()), nil
}

func newOllamaEmbedder(base *url.URL, hc *http.Client, model string, ins instruments) *OllamaEmbedder {
	return &OllamaEmbedder{client: api.NewClient(base, hc), model: model, server: serverAttrs(base), ins: ins}
}

// Model returns the model name, which an index records next to its vectors.
func (e *OllamaEmbedder) Model() string { return e.model }

// Embed sends all texts in one request. Truncation is switched off, so a text
// longer than the model's window is an error and not silently cut.
//
// Each call is one span, "embeddings <model>", with the input tokens Ollama
// reports for all texts together.
func (e *OllamaEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	base := slices.Concat([]attribute.KeyValue{
		attribute.String(telemetry.AttrOperation, opEmbeddings),
		attribute.String(attrProvider, providerOllama),
		attribute.String(attrRequestModel, e.model),
	}, e.server)
	ctx, span, start := startTimed(ctx, e.ins.tracer, opEmbeddings+" "+e.model, base)
	truncate := false
	resp, err := e.client.Embed(ctx, &api.EmbedRequest{
		Model:    e.model,
		Input:    texts,
		Truncate: &truncate,
	})
	end := time.Now()
	defer span.End(trace.WithTimestamp(end))
	labels := slices.Concat(base, telemetry.Tenant(ctx))

	if err == nil && len(resp.Embeddings) != len(texts) {
		err = fmt.Errorf("ollama embed: got %d vectors for %d texts", len(resp.Embeddings), len(texts))
	} else if errors.Is(err, syscall.ECONNREFUSED) {
		err = fmt.Errorf("%w: %v", ErrUnavailable, err)
	} else if err != nil {
		err = fmt.Errorf("ollama embed: %w", err)
	}

	// The conventions ask for the token count of every operation, 0 when the
	// response did not arrive.
	var inputTokens int
	if resp != nil {
		inputTokens = resp.PromptEvalCount
	}
	if err != nil {
		labels = slices.Concat(labels, []attribute.KeyValue{failSpan(span, err)})
	} else {
		span.SetAttributes(attribute.Int(attrInputTokens, inputTokens))
		if len(resp.Embeddings[0]) > 0 {
			span.SetAttributes(attribute.Int(attrDimensions, len(resp.Embeddings[0])))
		}
	}
	e.ins.embedDuration.Record(ctx, end.Sub(start).Seconds(), metric.WithAttributes(labels...))
	e.ins.embedTokens.Record(ctx, int64(inputTokens), metric.WithAttributes(labels...))
	if err != nil {
		return nil, err
	}
	return resp.Embeddings, nil
}
