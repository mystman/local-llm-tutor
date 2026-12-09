package llm

import (
	"context"
	"encoding/json"
	"time"
)

type Result struct {
	Answer   string
	Model    string
	Duration time.Duration
	// Token counts as the model server reports them; 0 when it reports none.
	// OutputTokens includes the model's thinking tokens.
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int // part of InputTokens served from the server's cache
}

type Client interface {
	Answer(ctx context.Context, prompt string, schema json.RawMessage) (Result, error)
}
