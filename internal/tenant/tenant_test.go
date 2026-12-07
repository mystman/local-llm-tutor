package tenant

import (
	"context"
	"testing"
)

func TestWithFrom(t *testing.T) {
	if _, ok := From(context.Background()); ok {
		t.Error("empty context: ok is true, want false")
	}
	if _, ok := From(With(context.Background(), "")); ok {
		t.Error("empty ID: ok is true, want false")
	}
	id, ok := From(With(context.Background(), "a"))
	if !ok || id != "a" {
		t.Errorf("From = %q, %v; want %q, true", id, ok, "a")
	}
}
