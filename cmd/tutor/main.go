package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/pgstore"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/server"
	"github.com/mystman/local-llm-tutor/internal/telemetry"
)

// The local models. scripts/setup-ollama.sh pulls both.
const (
	chatModel  = "qwen3:8b"
	embedModel = "embeddinggemma-2:270m"
)

// defaultMinScore is 0.70. In the eval (29 questions, chunks of 300 words) the
// best score was 0.628 to 0.678 for off-topic questions, 0.727 to 0.812 for
// near-miss questions (close to the book, not covered by it) and 0.763 to
// 0.879 for answerable ones. The last two ranges overlap, so no threshold
// separates them. At 0.70 the threshold refuses the off-topic questions and
// the chat model refused all five near-miss questions. 0.76 gave the same
// results with three fewer model calls, but only 0.003 above the lowest
// answerable score. A small sample with one model: a reading, not a proof.
const defaultMinScore = 0.70

// How long one /ask request may take, model call and retry together. In
// tests on an Apple M2 Pro an answer took 14 to 35 s, reasoning included, so
// 60 s leaves room. Change it with the -timeout flag.
const defaultTimeout = 60 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("tutor stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	timeout := flag.Duration("timeout", defaultTimeout, "deadline for one /ask request: search, model call and retry together")
	topK := flag.Int("top-k", 5, "how many chunks go into the prompt")
	minScore := flag.Float64("min-score", defaultMinScore, "refuse when the best chunk scores below this (0 to 1)")
	src := flag.String("src", "corpus/kubebuilder/docs/book/src", "folder with the book sources")
	manifest := flag.String("manifest", "corpus/files.txt", "list of the files to read, relative to -src")
	indexPath := flag.String("index", ".cache/index.json", "where the embedding index is saved")
	store := flag.String("store", "memory", "where to search: memory (the index file) or pg (PostgreSQL; every request needs an X-Tenant header, or a token with sign-in on)")
	dbURL := flag.String("db", "postgres://tutor_app@127.0.0.1:5432/tutor?sslmode=disable", "database for -store pg; the password is read from TUTOR_APP_PASSWORD")
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on; the default answers only on this machine, a pod uses :8080")
	oidcIssuer := flag.String("oidc-issuer", "", "sign-in: the issuer (iss) every token must carry, the identity provider's address as the browser reaches it; the three -oidc flags together turn sign-in on, with -store pg")
	oidcJWKS := flag.String("oidc-jwks", "", "sign-in: where the service fetches the identity provider's signing keys")
	oidcClient := flag.String("oidc-client", "", "sign-in: the web form's client ID, which every token must carry in aud")
	thinkFlag := flag.String("think", string(llm.ThinkDefault), "whether the chat model thinks before it answers: default (the model's choice; qwen3 thinks), on or off")
	flag.Parse()
	think, err := llm.ParseThink(*thinkFlag)
	if err != nil {
		return fmt.Errorf("-%w", err)
	}
	signIn := *oidcIssuer != "" || *oidcJWKS != "" || *oidcClient != ""
	switch {
	case *store != "memory" && *store != "pg":
		return fmt.Errorf("-store must be memory or pg, got %q", *store)
	case *timeout <= 0:
		return fmt.Errorf("-timeout must be positive, got %s", *timeout)
	case *topK <= 0:
		return fmt.Errorf("-top-k must be positive, got %d", *topK)
	case *minScore < 0 || *minScore > 1:
		return fmt.Errorf("-min-score must be between 0 and 1, got %v", *minScore)
	case signIn && (*oidcIssuer == "" || *oidcJWKS == "" || *oidcClient == ""):
		return errors.New("sign-in needs all three of -oidc-issuer, -oidc-jwks and -oidc-client")
	case signIn && *store != "pg":
		// The tenant comes from the token, and only the pg store has tenants.
		return errors.New("sign-in needs -store pg")
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	// Traces and metrics, only when OTEL_EXPORTER_OTLP_ENDPOINT is set. Before
	// the clients and the handler, which take the providers it installs.
	stopTelemetry, err := telemetry.Setup(context.Background(), "tutor", logger)
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		// Runs last: sends the spans and metrics of the final requests.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := stopTelemetry(ctx); err != nil {
			logger.Warn("telemetry shutdown", "error", err)
		}
	}()
	if endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); endpoint != "" {
		logger.Info("telemetry on", "endpoint", endpoint)
	}

	client, err := llm.NewOllama(chatModel, think)
	if err != nil {
		return err
	}
	embedder, err := llm.NewOllamaEmbedder(embedModel)
	if err != nil {
		return err
	}

	var searcher server.Searcher
	var tenants server.TenantLookup // only the pg store has tenants
	var ready server.ReadyCheck     // only the pg store has something to check
	switch *store {
	case "memory":
		ix, err := loadIndex(logger, embedder, *src, *manifest, *indexPath)
		if err != nil {
			return err
		}
		searcher = retrieval.Searcher{Index: ix, Embedder: embedder}
	case "pg":
		pool, err := openPool(*dbURL)
		if err != nil {
			return err
		}
		defer pool.Close()
		searcher = pgstore.Searcher{Pool: pool, Embedder: embedder}
		tenants = pgstore.Tenants{Pool: pool}.ID
		ready = pool.Ping
		logger.Info("store ready", "store", "pg")
	}

	handler := server.New(client, searcher, logger, server.Config{
		Timeout:  *timeout,
		TopK:     *topK,
		MinScore: *minScore,
	})
	var page server.SignIn // zero: sign-in off
	switch {
	case signIn:
		// The keys are fetched on first use and again for a key ID not seen
		// before, for example after the identity provider rotates its keys.
		keys := oidc.NewRemoteKeySet(context.Background(), *oidcJWKS)
		verifier := oidc.NewVerifier(*oidcIssuer, keys, &oidc.Config{ClientID: *oidcClient})
		handler = server.RequireToken(handler, verifier, tenants, logger)
		page = server.SignIn{Issuer: *oidcIssuer, ClientID: *oidcClient}
		logger.Info("sign-in on", "issuer", *oidcIssuer, "client_id", *oidcClient)
	case tenants != nil:
		handler = server.RequireTenant(handler, tenants, logger)
	}
	handler = server.WithPage(handler, page)            // the web form and /auth-config, outside the tenant check
	handler = server.WithProbes(handler, ready, logger) // /healthz and /readyz, also outside it

	// No WriteTimeout on purpose: a model call can take tens of seconds.
	// The per-request timeout belongs in the handler, as a context deadline.
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", srv.Addr, "timeout", timeout.String(), "top_k", *topK, "min_score", *minScore, "think", think)
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	}
}

// loadIndex reads the corpus and returns the in-memory index, built before the
// service listens. The first run embeds every chunk, which took about 16 s on
// an Apple M2 Pro; later runs load the saved file.
func loadIndex(logger *slog.Logger, embedder llm.Embedder, src, manifest, indexPath string) (*retrieval.Index, error) {
	chunks, err := retrieval.LoadCorpus(src, manifest, retrieval.DefaultOptions)
	if err != nil {
		return nil, fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}
	buildCtx, stopBuild := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopBuild()
	start := time.Now()
	ix, reused, err := retrieval.LoadOrBuild(buildCtx, embedder, embedModel, indexPath, chunks)
	if err != nil {
		return nil, fmt.Errorf("embedding index: %w", err)
	}
	logger.Info("index ready", "chunks", len(ix.Chunks), "reused", reused, "path", indexPath,
		"duration_ms", time.Since(start).Milliseconds())
	return ix, nil
}

// openPool connects to PostgreSQL as tutor_app and checks the connection, so a
// wrong address or password stops the service at start, not at the first
// question.
func openPool(url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("-db: %w", err)
	}
	if pw := os.Getenv("TUTOR_APP_PASSWORD"); pw != "" {
		cfg.ConnConfig.Password = pw
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return pool, nil
}
