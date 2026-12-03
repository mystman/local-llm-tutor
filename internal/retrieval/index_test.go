package retrieval

import (
	"context"
	"errors"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEmbedder maps each word to one of 16 slots, so texts that share words
// get similar vectors. It records how it was called.
type fakeEmbedder struct {
	calls     int
	batchSize []int
	err       error
	dims      int // 0 means 16
	zero      bool
}

func (f *fakeEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.calls++
	f.batchSize = append(f.batchSize, len(texts))
	if f.err != nil {
		return nil, f.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dims := f.dims
	if dims == 0 {
		dims = 16
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, dims)
		if !f.zero {
			for _, w := range strings.Fields(strings.ToLower(t)) {
				h := fnv.New32a()
				h.Write([]byte(w))
				v[int(h.Sum32())%dims]++
			}
		}
		out[i] = v
	}
	return out, nil
}

func testChunks() []Chunk {
	return []Chunk{
		{ID: "a.md#metrics", Text: "metrics endpoint prometheus scrape"},
		{ID: "b.md#webhook", Text: "admission webhook certificate"},
		{ID: "c.md#kind", Text: "kind cluster install local"},
	}
}

func TestBuildAndSearchRanksTheSharedWordsFirst(t *testing.T) {
	ctx := context.Background()
	emb := &fakeEmbedder{}
	ix, err := Build(ctx, emb, "fake", testChunks())
	if err != nil {
		t.Fatal(err)
	}

	hits, err := ix.Search(ctx, emb, "prometheus metrics", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	if hits[0].Chunk.ID != "a.md#metrics" {
		t.Errorf("top hit = %s, want a.md#metrics", hits[0].Chunk.ID)
	}
	if hits[0].Score <= hits[1].Score {
		t.Errorf("scores not in order: %v then %v", hits[0].Score, hits[1].Score)
	}
}

func TestSearchScoreIsOneForTheSameText(t *testing.T) {
	ctx := context.Background()
	emb := &fakeEmbedder{}
	ix, _ := Build(ctx, emb, "fake", testChunks())

	hits, err := ix.Search(ctx, emb, "kind cluster install local", 1)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(hits[0].Score-1) > 1e-6 {
		t.Errorf("score = %v, want 1", hits[0].Score)
	}
}

func TestSearchReturnsAtMostWhatTheIndexHolds(t *testing.T) {
	ctx := context.Background()
	emb := &fakeEmbedder{}
	ix, _ := Build(ctx, emb, "fake", testChunks())

	hits, err := ix.Search(ctx, emb, "anything", 10)
	if err != nil || len(hits) != 3 {
		t.Fatalf("hits = %d, err = %v; want 3, nil", len(hits), err)
	}
	if hits, _ := ix.Search(ctx, emb, "anything", 0); len(hits) != 0 {
		t.Errorf("k=0 gave %d hits", len(hits))
	}
}

func TestBuildSendsBatches(t *testing.T) {
	var chunks []Chunk
	for i := 0; i < embedBatch*2+3; i++ {
		chunks = append(chunks, Chunk{ID: "x" + string(rune('a'+i)), Text: "text"})
	}
	emb := &fakeEmbedder{}
	if _, err := Build(context.Background(), emb, "fake", chunks); err != nil {
		t.Fatal(err)
	}
	want := []int{embedBatch, embedBatch, 3}
	if len(emb.batchSize) != 3 || emb.batchSize[0] != want[0] || emb.batchSize[1] != want[1] || emb.batchSize[2] != want[2] {
		t.Errorf("batch sizes = %v, want %v", emb.batchSize, want)
	}
}

func TestBuildStoresVectorsOfLengthOne(t *testing.T) {
	ix, err := Build(context.Background(), &fakeEmbedder{}, "fake", testChunks())
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range ix.Vectors {
		if n := dot(v, v); math.Abs(n-1) > 1e-6 {
			t.Errorf("vector %d: squared length %v, want 1", i, n)
		}
	}
}

func TestBuildFailsOnEmbedderError(t *testing.T) {
	boom := errors.New("boom")
	_, err := Build(context.Background(), &fakeEmbedder{err: boom}, "fake", testChunks())
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want it to wrap boom", err)
	}
}

func TestBuildRejectsAZeroVector(t *testing.T) {
	if _, err := Build(context.Background(), &fakeEmbedder{zero: true}, "fake", testChunks()); err == nil {
		t.Error("want an error for a vector of length 0")
	}
}

func TestSearchRejectsAQuestionVectorOfAnotherSize(t *testing.T) {
	ctx := context.Background()
	ix, _ := Build(ctx, &fakeEmbedder{}, "fake", testChunks())

	_, err := ix.Search(ctx, &fakeEmbedder{dims: 8}, "question", 1)
	if err == nil || !strings.Contains(err.Error(), "different model") {
		t.Errorf("err = %v, want a size mismatch error", err)
	}
}

func TestSearchStopsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	emb := &fakeEmbedder{}
	ix, _ := Build(ctx, emb, "fake", testChunks())
	cancel()

	if _, err := ix.Search(ctx, emb, "question", 1); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	ctx := context.Background()
	emb := &fakeEmbedder{}
	ix, _ := Build(ctx, emb, "fake", testChunks())
	path := filepath.Join(t.TempDir(), "sub", "index.json")

	if err := ix.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file left behind: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != ix.Key || got.Model != "fake" || len(got.Chunks) != 3 || len(got.Vectors) != 3 {
		t.Fatalf("loaded index differs: %+v", got)
	}
	a, _ := ix.Search(ctx, emb, "webhook certificate", 1)
	b, _ := got.Search(ctx, emb, "webhook certificate", 1)
	if a[0].Chunk.ID != b[0].Chunk.ID || math.Abs(a[0].Score-b[0].Score) > 1e-9 {
		t.Errorf("search differs after reload: %v vs %v", a[0], b[0])
	}
}

func TestLoadRejectsADamagedIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte(`{"chunks":[{"ID":"a"}],"vectors":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("want an error when chunks and vectors do not match")
	}
}

func TestLoadOrBuild(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.json")
	chunks := testChunks()

	emb := &fakeEmbedder{}
	_, reused, err := LoadOrBuild(ctx, emb, "fake", path, chunks)
	if err != nil || reused {
		t.Fatalf("first call: reused = %v, err = %v; want false, nil", reused, err)
	}
	callsAfterBuild := emb.calls

	_, reused, err = LoadOrBuild(ctx, emb, "fake", path, chunks)
	if err != nil || !reused {
		t.Fatalf("second call: reused = %v, err = %v; want true, nil", reused, err)
	}
	if emb.calls != callsAfterBuild {
		t.Errorf("the embedder was called %d more times on a reused index", emb.calls-callsAfterBuild)
	}

	// A different model name makes the saved index stale.
	if _, reused, _ = LoadOrBuild(ctx, emb, "other-model", path, chunks); reused {
		t.Error("an index made with another model name was reused")
	}
	// So does a changed chunk text.
	changed := testChunks()
	changed[0].Text += " extra"
	if _, reused, _ = LoadOrBuild(ctx, emb, "other-model", path, changed); reused {
		t.Error("an index made from other chunk text was reused")
	}
}

func TestLoadOrBuildRebuildsADamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, reused, err := LoadOrBuild(context.Background(), &fakeEmbedder{}, "fake", path, testChunks())
	if err != nil || reused {
		t.Fatalf("reused = %v, err = %v; want false, nil", reused, err)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("the rebuilt file does not load: %v", err)
	}
}

func TestIndexKeyChangesWithTheInput(t *testing.T) {
	base := indexKey("m", testChunks())
	if base != indexKey("m", testChunks()) {
		t.Error("the key is not repeatable")
	}
	if base == indexKey("n", testChunks()) {
		t.Error("the key ignores the model")
	}
	c := testChunks()
	c[1].ID = "b.md#other"
	if base == indexKey("m", c) {
		t.Error("the key ignores chunk IDs")
	}
}
