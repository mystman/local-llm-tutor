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

	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
	"github.com/mystman/local-llm-tutor/internal/server"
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
	flag.Parse()
	switch {
	case *timeout <= 0:
		return fmt.Errorf("-timeout must be positive, got %s", *timeout)
	case *topK <= 0:
		return fmt.Errorf("-top-k must be positive, got %d", *topK)
	case *minScore < 0 || *minScore > 1:
		return fmt.Errorf("-min-score must be between 0 and 1, got %v", *minScore)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	client, err := llm.NewOllama(chatModel)
	if err != nil {
		return err
	}
	embedder, err := llm.NewOllamaEmbedder(embedModel)
	if err != nil {
		return err
	}

	// The index is built before the service listens. The first run embeds every
	// chunk, which took about 16 s on an Apple M2 Pro; later runs load the file.
	chunks, err := retrieval.LoadCorpus(*src, *manifest, retrieval.DefaultOptions)
	if err != nil {
		return fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}
	buildCtx, stopBuild := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	indexStart := time.Now()
	ix, reused, err := retrieval.LoadOrBuild(buildCtx, embedder, embedModel, *indexPath, chunks)
	stopBuild()
	if err != nil {
		return fmt.Errorf("embedding index: %w", err)
	}
	logger.Info("index ready", "chunks", len(ix.Chunks), "reused", reused, "path", *indexPath,
		"duration_ms", time.Since(indexStart).Milliseconds())

	handler := server.New(client, retrieval.Searcher{Index: ix, Embedder: embedder}, logger, server.Config{
		Timeout:  *timeout,
		TopK:     *topK,
		MinScore: *minScore,
	})

	// Local only: the service answers on this machine and nowhere else.
	// No WriteTimeout on purpose: a model call can take tens of seconds.
	// The per-request timeout belongs in the handler, as a context deadline.
	srv := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", srv.Addr, "timeout", timeout.String(), "top_k", *topK, "min_score", *minScore)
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
