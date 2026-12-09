package llm

import (
	"context"
	"encoding/json"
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

// ErrUnavailable means the model server could not be reached.
var ErrUnavailable = errors.New("model server unavailable")

// Ollama is a Client backed by a local Ollama server.
type Ollama struct {
	client *api.Client
	model  string
	server []attribute.KeyValue // server.address and server.port
	ins    instruments
}

// Compile-time check that Ollama satisfies Client.
var _ Client = (*Ollama)(nil)

// NewOllama builds a client for the given chat model. The server address comes
// from OLLAMA_HOST, or the default local address when it is unset. Nothing is
// sent over the network here. Spans and metrics go to the global providers.
func NewOllama(model string) (*Ollama, error) {
	return newOllama(envconfig.Host(), http.DefaultClient, model, globalInstruments()), nil
}

func newOllama(base *url.URL, hc *http.Client, model string, ins instruments) *Ollama {
	return &Ollama{client: api.NewClient(base, hc), model: model, server: serverAttrs(base), ins: ins}
}

// Answer sends the prompt as one user message and returns the model's reply.
// The schema goes into the request's format field; a nil schema means free text.
//
// Each call is one span, "chat <model>", with the token counts Ollama reports,
// and adds to the token counters, labelled with the tenant in ctx if any.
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

	base := slices.Concat([]attribute.KeyValue{
		attribute.String(telemetry.AttrOperation, opChat),
		attribute.String(attrProvider, providerOllama),
		attribute.String(attrRequestModel, o.model),
	}, o.server)
	ctx, span, start := startTimed(ctx, o.ins.tracer, opChat+" "+o.model, base)
	var reply api.ChatResponse
	err := o.client.Chat(ctx, req, func(r api.ChatResponse) error {
		reply = r
		return nil
	})
	end := time.Now()
	defer span.End(trace.WithTimestamp(end))
	labels := slices.Concat(base, telemetry.Tenant(ctx))

	if err != nil {
		// A refused connection means the server is not running. A deadline
		// error stays wrapped, so errors.Is(err, context.DeadlineExceeded)
		// still works for the caller (not yet tested against the real client).
		if errors.Is(err, syscall.ECONNREFUSED) {
			err = fmt.Errorf("%w: %v", ErrUnavailable, err)
		} else {
			err = fmt.Errorf("ollama chat: %w", err)
		}
		et := failSpan(span, err)
		o.ins.inferenceDuration.Record(ctx, end.Sub(start).Seconds(), metric.WithAttributes(slices.Concat(labels, []attribute.KeyValue{et})...))
		return Result{}, err
	}

	res := Result{
		Answer:       reply.Message.Content,
		Model:        o.model,
		Duration:     end.Sub(start),
		InputTokens:  reply.PromptEvalCount,
		OutputTokens: reply.EvalCount,
	}
	if reply.PromptEvalCachedCount != nil {
		res.CachedInputTokens = *reply.PromptEvalCachedCount
	}

	if reply.Model != "" {
		resp := attribute.String(attrResponseModel, reply.Model)
		span.SetAttributes(resp)
		labels = slices.Concat(labels, []attribute.KeyValue{resp})
	}
	span.SetAttributes(
		attribute.Int(attrInputTokens, res.InputTokens),
		attribute.Int(attrOutputTokens, res.OutputTokens),
	)
	if res.CachedInputTokens > 0 {
		span.SetAttributes(attribute.Int(attrCacheReadTokens, res.CachedInputTokens))
	}
	o.ins.inferenceDuration.Record(ctx, res.Duration.Seconds(), metric.WithAttributes(labels...))

	// The conventions allow only positive token measurements, so a zero is
	// left out rather than recorded.
	tokens := metric.WithAttributes(slices.Concat(labels, []attribute.KeyValue{attribute.String(attrModality, "text")})...)
	if res.InputTokens > 0 {
		o.ins.inputTokens.Add(ctx, int64(res.InputTokens), tokens)
	}
	if res.OutputTokens > 0 {
		o.ins.outputTokens.Add(ctx, int64(res.OutputTokens), tokens)
	}
	if res.CachedInputTokens > 0 {
		o.ins.cacheReadTokens.Add(ctx, int64(res.CachedInputTokens), tokens)
	}
	return res, nil
}
