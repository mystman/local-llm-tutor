package pgstore

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
)

// Without a tenant the search must fail before it touches the database or the
// embedder, which is why both can be nil here.
func TestSearchWithoutTenant(t *testing.T) {
	_, err := Searcher{}.Search(context.Background(), "What is a controller?", 5)
	if !errors.Is(err, ErrNoTenant) {
		t.Fatalf("err = %v, want ErrNoTenant", err)
	}
}

func TestVectorText(t *testing.T) {
	if got, want := VectorText([]float32{1, -0.5, 1e-7}), "[1,-0.5,1e-07]"; got != want {
		t.Errorf("VectorText = %q, want %q", got, want)
	}
	if got, want := VectorText(nil), "[]"; got != want {
		t.Errorf("VectorText(nil) = %q, want %q", got, want)
	}
}

// Every number must read back as exactly the same float32, or the stored
// vectors would differ from the in-memory index.
func TestVectorTextRoundTrip(t *testing.T) {
	v := []float32{0.1, -0.035655, 1.0 / 3, math.SmallestNonzeroFloat32, math.MaxFloat32, -0.000012345678}
	s := VectorText(v)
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
