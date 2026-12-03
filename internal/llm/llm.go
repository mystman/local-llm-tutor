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
}

type Client interface {
	Answer(ctx context.Context, prompt string, schema json.RawMessage) (Result, error)
}
