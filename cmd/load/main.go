// Command load writes the chunks and their embeddings into PostgreSQL for one tenant.
//
//	(set -a; . ./.env; go run ./cmd/load -tenant "School A")
//
// It connects as tutor_owner, creates the tenant if it does not exist yet, and
// replaces all of that tenant's chunks in one transaction. The vectors come
// from the same embedding index the service uses (.cache/index.json, built
// first if it is missing or stale), so both stores hold the same vectors.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

// embedModel must match the service's, or the stored vectors cannot be
// compared with its question vectors.
const embedModel = "embeddinggemma-2:270m"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(1)
	}
}

func run() error {
	tenant := flag.String("tenant", "", "name of the tenant to load the chunks for (required)")
	dbURL := flag.String("db", "postgres://tutor_owner@127.0.0.1:5432/tutor?sslmode=disable", "database to write to; the password is read from TUTOR_OWNER_PASSWORD")
	src := flag.String("src", "corpus/kubebuilder/docs/book/src", "folder with the book sources")
	manifest := flag.String("manifest", "corpus/files.txt", "list of the files to read, relative to -src")
	indexPath := flag.String("index", ".cache/index.json", "where the embedding index is saved")
	prefix := flag.String("prefix", "", "load only the chunks of files whose path starts with this, such as plugins/extending/")
	flag.Parse()
	if *tenant == "" {
		return errors.New("-tenant is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	chunks, err := retrieval.LoadCorpus(*src, *manifest, retrieval.DefaultOptions)
	if err != nil {
		return fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}
	embedder, err := llm.NewOllamaEmbedder(embedModel)
	if err != nil {
		return err
	}
	ix, reused, err := retrieval.LoadOrBuild(ctx, embedder, embedModel, *indexPath, chunks)
	if err != nil {
		return fmt.Errorf("embedding index: %w", err)
	}
	if *prefix != "" {
		ix = onlyFiles(ix, *prefix)
		if len(ix.Chunks) == 0 {
			return fmt.Errorf("no chunks in files whose path starts with %q", *prefix)
		}
	}

	cfg, err := pgx.ParseConfig(*dbURL)
	if err != nil {
		return fmt.Errorf("-db: %w", err)
	}
	if pw := os.Getenv("TUTOR_OWNER_PASSWORD"); pw != "" {
		cfg.Password = pw
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(context.Background())

	n, err := load(ctx, conn, *tenant, ix)
	if err != nil {
		return err
	}
	fmt.Printf("tenant %q: %d chunks loaded (index reused: %v)\n", *tenant, n, reused)
	return nil
}

// load replaces the tenant's chunks with the chunks of ix, in one transaction,
// and returns how many the tenant has afterwards.
func load(ctx context.Context, conn *pgx.Conn, tenant string, ix *retrieval.Index) (int, error) {
	// The tenants table has no row-level security, and tutor_owner owns it.
	if _, err := conn.Exec(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT (name) DO NOTHING`, tenant); err != nil {
		return 0, fmt.Errorf("create tenant: %w", err)
	}
	var tenantID string
	if err := conn.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1`, tenant).Scan(&tenantID); err != nil {
		return 0, fmt.Errorf("find tenant: %w", err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) // does nothing once the transaction is committed

	// Row-level security (db/003_rls.sql) lets this transaction see and write
	// only the rows of the tenant set here. The true keeps the setting to this
	// transaction.
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return 0, fmt.Errorf("set tenant: %w", err)
	}
	// With row-level security on, the WHERE changes nothing. It is there so
	// that a table without it cannot lose the other tenants' rows.
	if _, err := tx.Exec(ctx, `DELETE FROM chunks WHERE tenant_id = $1`, tenantID); err != nil {
		return 0, fmt.Errorf("delete old chunks: %w", err)
	}
	for i, c := range ix.Chunks {
		_, err := tx.Exec(ctx,
			`INSERT INTO chunks (tenant_id, id, file, heading, text, model, embedding)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::vector)`,
			tenantID, c.ID, c.File, c.Heading, c.Text, ix.Model, vectorText(ix.Vectors[i]))
		if err != nil {
			return 0, fmt.Errorf("chunk %s: %w", c.ID, err)
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM chunks`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count chunks: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return n, nil
}

// onlyFiles returns the chunks of ix whose file path starts with prefix, with
// their vectors. It filters after the index is built, so the saved index file
// always covers the whole corpus.
func onlyFiles(ix *retrieval.Index, prefix string) *retrieval.Index {
	out := &retrieval.Index{Model: ix.Model}
	for i, c := range ix.Chunks {
		if strings.HasPrefix(c.File, prefix) {
			out.Chunks = append(out.Chunks, c)
			out.Vectors = append(out.Vectors, ix.Vectors[i])
		}
	}
	return out
}

// vectorText writes v in pgvector's text form, "[x1,x2,...]". Each number gets
// the fewest digits that read back as the same float32, so the database holds
// exactly the vector the in-memory index holds.
func vectorText(v []float32) string {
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
