// Package tenant carries the tenant of a request in its context, from the
// HTTP middleware that finds it to the store that searches its chunks.
package tenant

import "context"

type key struct{}

// With returns a copy of ctx that carries the tenant ID.
func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, key{}, id)
}

// From returns the tenant ID in ctx; ok is false when there is none.
func From(ctx context.Context) (id string, ok bool) {
	id, ok = ctx.Value(key{}).(string)
	return id, ok && id != ""
}
