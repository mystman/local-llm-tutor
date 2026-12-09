// Package tenant carries the tenant of a request in its context, from the
// HTTP middleware that finds it to the store that searches its chunks. The ID
// is for the database; the name is for logs and telemetry.
package tenant

import "context"

type (
	idKey   struct{}
	nameKey struct{}
)

// With returns a copy of ctx that carries the tenant ID.
func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, idKey{}, id)
}

// From returns the tenant ID in ctx; ok is false when there is none.
func From(ctx context.Context) (id string, ok bool) {
	id, ok = ctx.Value(idKey{}).(string)
	return id, ok && id != ""
}

// WithName returns a copy of ctx that carries the tenant's name, as the
// tenants table has it.
func WithName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, nameKey{}, name)
}

// Name returns the tenant's name in ctx; ok is false when there is none.
func Name(ctx context.Context) (name string, ok bool) {
	name, ok = ctx.Value(nameKey{}).(string)
	return name, ok && name != ""
}
