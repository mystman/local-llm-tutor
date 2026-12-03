// Command chunks shows how the corpus is cut into chunks. It needs no model.
//
//	go run ./cmd/chunks                       summary and one line per chunk
//	go run ./cmd/chunks -file reference/metrics.md -show   the text of one file's chunks
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	src := flag.String("src", "corpus/kubebuilder/docs/book/src", "folder with the book sources")
	manifest := flag.String("manifest", "corpus/files.txt", "list of the files to read, relative to -src")
	file := flag.String("file", "", "only show chunks of this file (a path from the manifest)")
	show := flag.Bool("show", false, "print the text of each chunk")
	maxWords := flag.Int("max", retrieval.DefaultOptions.MaxWords, "split sections longer than this many words")
	minWords := flag.Int("min", retrieval.DefaultOptions.MinWords, "merge sections shorter than this many words")
	flag.Parse()

	chunks, err := retrieval.LoadCorpus(*src, *manifest, retrieval.Options{MaxWords: *maxWords, MinWords: *minWords})
	if err != nil {
		return fmt.Errorf("%w (run scripts/fetch-corpus.sh first?)", err)
	}

	var sizes []int
	for _, c := range chunks {
		sizes = append(sizes, wordCount(c.Text))
	}
	sort.Ints(sizes)
	fmt.Printf("%d chunks; words per chunk: min %d, median %d, max %d (max %d, min %d)\n\n",
		len(chunks), sizes[0], sizes[len(sizes)/2], sizes[len(sizes)-1], *maxWords, *minWords)

	for _, c := range chunks {
		if *file != "" && c.File != *file {
			continue
		}
		fmt.Printf("%4d  %s\n", wordCount(c.Text), c.ID)
		if *show {
			fmt.Printf("\n%s\n\n----\n\n", c.Text)
		}
	}
	return nil
}

func wordCount(s string) int {
	n, in := 0, false
	for _, r := range s {
		space := r == ' ' || r == '\n' || r == '\t' || r == '\r'
		if !space && !in {
			n++
		}
		in = !space
	}
	return n
}
