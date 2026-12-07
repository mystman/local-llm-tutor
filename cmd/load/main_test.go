package main

import (
	"testing"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

func TestOnlyFiles(t *testing.T) {
	ix := &retrieval.Index{
		Model: "m",
		Chunks: []retrieval.Chunk{
			{ID: "a", File: "plugins/extending/x.md"},
			{ID: "b", File: "reference/y.md"},
			{ID: "c", File: "plugins/extending.md"},
			{ID: "d", File: "plugins/extending/z.md"},
		},
		Vectors: [][]float32{{1}, {2}, {3}, {4}},
	}
	got := onlyFiles(ix, "plugins/extending/")
	if got.Model != "m" {
		t.Errorf("model = %q, want %q", got.Model, "m")
	}
	if len(got.Chunks) != 2 || got.Chunks[0].ID != "a" || got.Chunks[1].ID != "d" {
		t.Fatalf("chunks = %+v, want a and d", got.Chunks)
	}
	// Each vector must stay with its own chunk.
	if got.Vectors[0][0] != 1 || got.Vectors[1][0] != 4 {
		t.Errorf("vectors = %v, want [[1] [4]]", got.Vectors)
	}
	if n := len(onlyFiles(ix, "nothing/").Chunks); n != 0 {
		t.Errorf("no match: got %d chunks, want 0", n)
	}
}
