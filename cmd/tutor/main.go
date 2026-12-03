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
	"github.com/mystman/local-llm-tutor/internal/server"
)

// The local chat model. Pull it first with: ollama pull qwen3:8b
const chatModel = "qwen3:8b"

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
	timeout := flag.Duration("timeout", defaultTimeout, "deadline for one /ask request, model call and retry together")
	flag.Parse()
	if *timeout <= 0 {
		return fmt.Errorf("-timeout must be positive, got %s", *timeout)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	client, err := llm.NewOllama(chatModel)
	if err != nil {
		return err
	}
	handler := server.New(client, logger, *timeout)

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
		logger.Info("listening", "addr", srv.Addr, "timeout", timeout.String())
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
