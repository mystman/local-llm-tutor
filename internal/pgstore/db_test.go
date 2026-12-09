package pgstore

// These tests read the local tutor database as tutor_app, with the password
// from TUTOR_APP_PASSWORD or from the repository's .env file. They need the two
// tenants docs/postgres.md loads: School A (the whole corpus) and School B (only
// plugins/extending/). When no database answers, they are skipped.
// TUTOR_TEST_DB points them at another database.

import (
	"cmp"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

const testDBURL = "postgres://tutor_app@127.0.0.1:5432/tutor?sslmode=disable"

// fixedEmbedder returns the same unit vector for every question. The tests
// check which rows come back, not their order, so any vector will do.
type fixedEmbedder struct{}

func (fixedEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	v := make([]float32, 768)
	v[0] = 1
	return [][]float32{v}, nil
}

// testDB opens a pool with one connection, so every step of a test runs on
// the same connection, and returns the IDs of School A and School B.
func testDB(t *testing.T) (pool *pgxpool.Pool, schoolA, schoolB string) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(cmp.Or(os.Getenv("TUTOR_TEST_DB"), testDBURL))
	if err != nil {
		t.Fatal(err)
	}
	if pw := cmp.Or(os.Getenv("TUTOR_APP_PASSWORD"), envFileValue("TUTOR_APP_PASSWORD")); pw != "" {
		cfg.ConnConfig.Password = pw
	}
	cfg.MaxConns = 1
	pool, err = pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("no database at %s:%d: %v", cfg.ConnConfig.Host, cfg.ConnConfig.Port, err)
	}

	lookup := func(name string) string {
		id, ok, err := Tenants{Pool: pool}.ID(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatalf("tenant %q not found; load it first (see docs/postgres.md)", name)
		}
		return id
	}
	return pool, lookup("School A"), lookup("School B")
}

// envFileValue returns the value of key in the repository's .env file, which
// scripts/setup-postgres.sh writes, or "" when the file or the key is missing.
func envFileValue(key string) string {
	b, err := os.ReadFile("../../.env")
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// School B holds only the chunks under plugins/extending/, School A the whole
// corpus. If row-level security let School B see School A's rows, School B
// would get chunks from other files too.
func TestDBTenantSeesOnlyItsOwnChunks(t *testing.T) {
	pool, schoolA, schoolB := testDB(t)
	ctx := context.Background()
	s := Searcher{Pool: pool, Embedder: fixedEmbedder{}}
	const all = 10000 // more than the corpus has, so every visible row comes back

	hitsA, err := s.Search(tenant.With(ctx, schoolA), "q", all)
	if err != nil {
		t.Fatal(err)
	}
	hitsB, err := s.Search(tenant.With(ctx, schoolB), "q", all)
	if err != nil {
		t.Fatal(err)
	}
	if len(hitsB) == 0 {
		t.Fatal("School B has no chunks; load it first (see docs/postgres.md)")
	}
	var foreign []string
	for _, h := range hitsB {
		if !strings.HasPrefix(h.Chunk.File, "plugins/extending/") {
			foreign = append(foreign, h.Chunk.ID)
		}
	}
	if len(foreign) > 0 {
		t.Errorf("School B got %d chunks it does not hold, such as %s", len(foreign), foreign[0])
	}
	if len(hitsA) <= len(hitsB) {
		t.Errorf("School A got %d chunks and School B %d; School A holds the whole corpus, so it should get more", len(hitsA), len(hitsB))
	}
}

// The tenant is set for one transaction only. On the same connection, a
// query after a search must see no rows at all.
func TestDBTenantEndsWithTheTransaction(t *testing.T) {
	pool, schoolA, _ := testDB(t)
	ctx := context.Background()

	if _, err := (Searcher{Pool: pool, Embedder: fixedEmbedder{}}).Search(tenant.With(ctx, schoolA), "q", 5); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM chunks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("after the search, %d rows are visible without a tenant, want 0", n)
	}
}
