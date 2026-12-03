// Command search finds the chunks that best match a question, with their
// scores. It needs Ollama running and the embedding model pulled. The first run
// embeds all chunks and saves the index; later runs reuse it.
//
//	go run ./cmd/search "How do I expose metrics for Prometheus?"
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/mystman/local-llm-tutor/internal/eval"
	"github.com/mystman/local-llm-tutor/internal/llm"
	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

const embedModel = "embeddinggemma-2:270m"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	src := flag.String("src", "corpus/kubebuilder/docs/book/src", "folder with the book sources")
	manifest := flag.String("manifest", "corpus/files.txt", "list of the files to read, relative to -src")
	indexPath := flag.String("index", ".cache/index.json", "where the index is saved")
	extra := flag.String("extra", "", "also index this Markdown file (the eval's injection document); use a different -index")
	k := flag.Int("k", 5, "how many chunks to show")
	timeout := flag.Duration("timeout", 5*time.Minute, "limit for the whole run")
	flag.Parse()

	question := strings.TrimSpace(strings.Join(flag.Args(), " "))
	if question == "" {
		return fmt.Errorf("usage: go run ./cmd/search [flags] \"question\"")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	chunks, err := retrieval.LoadCorpus(*src, *manifest, retrieval.DefaultOptions)
	if err != nil {
		return fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}
	if *extra != "" {
		more, err := eval.LoadExtra(*extra, filepath.Base(*extra), retrieval.DefaultOptions)
		if err != nil {
			return err
		}
		chunks = append(chunks, more...)
	}
	emb, err := llm.NewOllamaEmbedder(embedModel)
	if err != nil {
		return err
	}

	start := time.Now()
	ix, reused, err := retrieval.LoadOrBuild(ctx, emb, embedModel, *indexPath, chunks)
	if err != nil {
		return err
	}
	how := "built and saved"
	if reused {
		how = "reused"
	}
	fmt.Fprintf(os.Stderr, "index %s: %d chunks, %s in %.1fs\n", how, len(ix.Chunks), *indexPath, time.Since(start).Seconds())

	hits, err := ix.Search(ctx, emb, question, *k)
	if err != nil {
		return err
	}
	for i, h := range hits {
		fmt.Printf("#%d  %.4f  %s\n", i+1, h.Score, h.Chunk.ID)
	}
	return nil
}
