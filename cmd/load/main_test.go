package main

import (
	"math"
	"strconv"
	"strings"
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

func TestVectorText(t *testing.T) {
	if got, want := vectorText([]float32{1, -0.5, 1e-7}), "[1,-0.5,1e-07]"; got != want {
		t.Errorf("vectorText = %q, want %q", got, want)
	}
	if got, want := vectorText(nil), "[]"; got != want {
		t.Errorf("vectorText(nil) = %q, want %q", got, want)
	}
}

// Every number must read back as exactly the same float32, or the stored
// vectors would differ from the in-memory index.
func TestVectorTextRoundTrip(t *testing.T) {
	v := []float32{0.1, -0.035655, 1.0 / 3, math.SmallestNonzeroFloat32, math.MaxFloat32, -0.000012345678}
	s := vectorText(v)
	parts := strings.Split(strings.Trim(s, "[]"), ",")
	if len(parts) != len(v) {
		t.Fatalf("got %d numbers, want %d: %s", len(parts), len(v), s)
	}
	for i, p := range parts {
		f, err := strconv.ParseFloat(p, 32)
		if err != nil {
			t.Fatalf("number %d %q: %v", i, p, err)
		}
		if math.Float32bits(float32(f)) != math.Float32bits(v[i]) {
			t.Errorf("number %d: %q reads back as %v, want %v", i, p, float32(f), v[i])
		}
	}
}
