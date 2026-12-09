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

func TestWithNameName(t *testing.T) {
	if _, ok := Name(context.Background()); ok {
		t.Error("empty context: ok is true, want false")
	}
	if _, ok := Name(WithName(context.Background(), "")); ok {
		t.Error("empty name: ok is true, want false")
	}
	ctx := WithName(With(context.Background(), "id-a"), "School A")
	name, ok := Name(ctx)
	if !ok || name != "School A" {
		t.Errorf("Name = %q, %v; want %q, true", name, ok, "School A")
	}
	if id, _ := From(ctx); id != "id-a" {
		t.Errorf("From = %q, want %q: the name must not replace the ID", id, "id-a")
	}
}
