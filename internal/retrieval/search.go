package retrieval

import (
	"context"

	"github.com/mystman/local-llm-tutor/internal/llm"
)

// Searcher pairs an index with the embedder that made it. The two must use the
// same model, which is why they travel together.
type Searcher struct {
	Index    *Index
	Embedder llm.Embedder
}

// Search returns the k best chunks for the question, best first.
func (s Searcher) Search(ctx context.Context, question string, k int) ([]Hit, error) {
	return s.Index.Search(ctx, s.Embedder, question, k)
}
