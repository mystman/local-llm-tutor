// Package pgstore searches the chunks in PostgreSQL with pgvector. Row-level
// security (db/003_rls.sql) limits every query to the tenant of the request.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/tenant"
)

// ErrNoTenant means the request context carries no tenant. Row-level security
// would then return no rows, and the service would answer "no source" as if
// the book had nothing on the question; failing makes the mistake visible.
var ErrNoTenant = errors.New("no tenant in the request context")

// Searcher searches the chunks of the request's tenant. It implements
// server.Searcher.
type Searcher struct {
	Pool     *pgxpool.Pool
	Embedder llm.Embedder
}

// Search returns the k best chunks of the tenant in ctx, best first.
func (s Searcher) Search(ctx context.Context, question string, k int) ([]retrieval.Hit, error) {
	tenantID, ok := tenant.From(ctx)
	if !ok {
		return nil, ErrNoTenant
	}
	if k <= 0 {
		return nil, nil
	}
	q, err := retrieval.QuestionVector(ctx, s.Embedder, question)
	if err != nil {
		return nil, err
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) // does nothing once the transaction is committed

	// The true keeps the setting to this transaction, so the pooled connection
	// does not carry the tenant into the next request.
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return nil, fmt.Errorf("set tenant: %w", err)
	}
	// If the planner uses the HNSW index (db/004_hnsw.sql), row-level security
	// drops the other tenants' rows only after the index has picked its
	// candidates, so fewer than k could come back. An iterative scan keeps
	// searching until k rows are left, in exact distance order. On any other
	// plan it does nothing.
	if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = strict_order`); err != nil {
		return nil, fmt.Errorf("set iterative scan: %w", err)
	}
	// No tenant condition here: row-level security adds it. <#> is the negative
	// inner product, so minus it is the score the in-memory index computes.
	rows, err := tx.Query(ctx, `
		SELECT id, file, heading, text, (embedding <#> $1::vector) * -1
		FROM chunks
		ORDER BY embedding <#> $1::vector
		LIMIT $2`, VectorText(q), k)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (retrieval.Hit, error) {
		var h retrieval.Hit
		err := row.Scan(&h.Chunk.ID, &h.Chunk.File, &h.Chunk.Heading, &h.Chunk.Text, &h.Score)
		return h, err
	})
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return hits, nil
}

// Tenants looks tenants up by name.
type Tenants struct {
	Pool *pgxpool.Pool
}

// ID returns the ID of the tenant with this name; ok is false when there is
// none. The tenants table has no row-level security.
func (t Tenants) ID(ctx context.Context, name string) (id string, ok bool, err error) {
	err = t.Pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("look up tenant: %w", err)
	}
	return id, true, nil
}

// VectorText writes v in pgvector's text form, "[x1,x2,...]". Each number gets
// the fewest digits that read back as the same float32, so the database holds
// exactly the vector the in-memory index holds.
func VectorText(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 12)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}
