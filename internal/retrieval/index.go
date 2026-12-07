package retrieval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/mystman/local-llm-tutor/internal/llm"
)

// embedBatch is how many chunks go to the model in one request. A starting
// value, not tuned.
const embedBatch = 16

// Index holds the chunks and one vector per chunk. All vectors have length 1,
// so the dot product of two vectors is the cosine of the angle between them.
type Index struct {
	// Key says what the vectors were made from: the model and every chunk. A
	// saved index with a different key is stale.
	Key     string      `json:"key"`
	Model   string      `json:"model"`
	Chunks  []Chunk     `json:"chunks"`
	Vectors [][]float32 `json:"vectors"`
}

// Hit is one search result.
type Hit struct {
	Chunk Chunk
	// Score is the dot product with the question vector: 1 for the same
	// direction, 0 for a right angle.
	Score float64
}

// indexKey changes when the model, a chunk ID or a chunk text changes. That
// covers a new embedding model, new chunk sizes and a new corpus version.
func indexKey(model string, chunks []Chunk) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%d\n", model, len(chunks))
	for _, c := range chunks {
		fmt.Fprintf(h, "%d:%s\n%d:%s\n", len(c.ID), c.ID, len(c.Text), c.Text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Build embeds every chunk, in batches, and returns the index. The model name
// is only recorded; the Embedder decides which model runs.
func Build(ctx context.Context, emb llm.Embedder, model string, chunks []Chunk) (*Index, error) {
	vecs := make([][]float32, 0, len(chunks))
	for i := 0; i < len(chunks); i += embedBatch {
		end := min(i+embedBatch, len(chunks))
		texts := make([]string, 0, end-i)
		for _, c := range chunks[i:end] {
			texts = append(texts, c.Text)
		}
		got, err := emb.Embed(ctx, texts)
		if err != nil {
			return nil, fmt.Errorf("embed chunks %d to %d: %w", i, end-1, err)
		}
		if len(got) != len(texts) {
			return nil, fmt.Errorf("embed chunks %d to %d: got %d vectors for %d texts", i, end-1, len(got), len(texts))
		}
		for j, v := range got {
			nv, err := normalize(v)
			if err != nil {
				return nil, fmt.Errorf("chunk %s: %w", chunks[i+j].ID, err)
			}
			vecs = append(vecs, nv)
		}
	}
	if len(vecs) > 0 {
		dim := len(vecs[0])
		for i, v := range vecs {
			if len(v) != dim {
				return nil, fmt.Errorf("chunk %s: vector has %d numbers, the first has %d", chunks[i].ID, len(v), dim)
			}
		}
	}
	return &Index{Key: indexKey(model, chunks), Model: model, Chunks: chunks, Vectors: vecs}, nil
}

// Search embeds the question and returns the k chunks with the highest score,
// best first. It returns fewer when the index holds fewer chunks.
func (ix *Index) Search(ctx context.Context, emb llm.Embedder, question string, k int) ([]Hit, error) {
	if len(ix.Vectors) == 0 || k <= 0 {
		return nil, nil
	}
	q, err := QuestionVector(ctx, emb, question)
	if err != nil {
		return nil, err
	}
	if len(q) != len(ix.Vectors[0]) {
		return nil, fmt.Errorf("question vector has %d numbers, the index has %d (different model?)", len(q), len(ix.Vectors[0]))
	}

	hits := make([]Hit, len(ix.Chunks))
	for i, c := range ix.Chunks {
		hits[i] = Hit{Chunk: c, Score: dot(q, ix.Vectors[i])}
	}
	// Stable, so equal scores keep the corpus order and the result is repeatable.
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].Score > hits[b].Score })
	return hits[:min(k, len(hits))], nil
}

// QuestionVector embeds the question and scales the vector to length 1, as the
// chunk vectors are, so its dot product with a chunk is the score that
// -min-score is compared with. Every store uses it.
func QuestionVector(ctx context.Context, emb llm.Embedder, question string) ([]float32, error) {
	got, err := emb.Embed(ctx, []string{question})
	if err != nil {
		return nil, fmt.Errorf("embed question: %w", err)
	}
	if len(got) != 1 {
		return nil, fmt.Errorf("embed question: got %d vectors, want 1", len(got))
	}
	q, err := normalize(got[0])
	if err != nil {
		return nil, fmt.Errorf("question: %w", err)
	}
	return q, nil
}

// Save writes the index to path as JSON. It writes a temporary file first, so
// a crash cannot leave a half-written index behind.
func (ix *Index) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create index folder: %w", err)
	}
	b, err := json.Marshal(ix)
	if err != nil {
		return fmt.Errorf("encode index: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("write index: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace index: %w", err)
	}
	return nil
}

// Load reads an index saved by Save.
func Load(path string) (*Index, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ix Index
	if err := json.Unmarshal(b, &ix); err != nil {
		return nil, fmt.Errorf("decode index %s: %w", path, err)
	}
	if len(ix.Chunks) != len(ix.Vectors) {
		return nil, fmt.Errorf("index %s is damaged: %d chunks, %d vectors", path, len(ix.Chunks), len(ix.Vectors))
	}
	return &ix, nil
}

// LoadOrBuild returns the saved index at path when it was made from the same
// model and chunks, and otherwise builds a new one and saves it. The second
// result tells which happened: true when the saved index was reused.
func LoadOrBuild(ctx context.Context, emb llm.Embedder, model, path string, chunks []Chunk) (*Index, bool, error) {
	if ix, err := Load(path); err == nil && ix.Key == indexKey(model, chunks) {
		return ix, true, nil
	}
	// The file is missing, damaged or stale: build a new index and overwrite it.
	ix, err := Build(ctx, emb, model, chunks)
	if err != nil {
		return nil, false, err
	}
	if err := ix.Save(path); err != nil {
		return nil, false, err
	}
	return ix, false, nil
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

// normalize scales v to length 1. The model's vectors already have length 1
// (measured: 0.999999 to 1.000001), but the search relies on it, so it is
// enforced here instead of assumed.
func normalize(v []float32) ([]float32, error) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	n := math.Sqrt(sum)
	if n == 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, errors.New("vector has length 0 or is not a number")
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / n)
	}
	return out, nil
}
