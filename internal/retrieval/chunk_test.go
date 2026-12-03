package retrieval

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func words(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }

var small = Options{MaxWords: 300, MinWords: 10}

func TestSplitSections(t *testing.T) {
	content := "# Title\n\n" + words(50) + "\n\n## Second\n\n" + words(50) + "\n"
	got := Split("a.md", content, small)

	if len(got) != 2 {
		t.Fatalf("got %d chunks, want 2: %+v", len(got), got)
	}
	wantIDs := []string{"a.md#title", "a.md#second"}
	for i, c := range got {
		if c.ID != wantIDs[i] {
			t.Errorf("chunk %d ID = %q, want %q", i, c.ID, wantIDs[i])
		}
		if c.File != "a.md" {
			t.Errorf("chunk %d File = %q, want a.md", i, c.File)
		}
	}
	if !strings.HasPrefix(got[1].Text, "## Second") {
		t.Errorf("chunk text should start with its heading, got %q", got[1].Text[:20])
	}
	if got[1].Heading != "Second" {
		t.Errorf("Heading = %q, want Second", got[1].Heading)
	}
}

func TestSplitDropsDirectivesAndEmptyCodeBlocks(t *testing.T) {
	content := "# T\n\n" + words(50) + "\n\n```yaml\n{{#include ./x.yaml}}\n```\n\n{{#markerdocs CLI: generic}}\n"
	got := Split("a.md", content, small)

	if len(got) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(got), got)
	}
	if strings.Contains(got[0].Text, "{{#") || strings.Contains(got[0].Text, "```") {
		t.Errorf("directive or empty code block left in the text: %q", got[0].Text)
	}
}

func TestHeadingInsideCodeBlockIsNotAHeading(t *testing.T) {
	content := "# Title\n\n" + words(30) + "\n\n```bash\n# a comment, not a heading\nls\n```\n\n" + words(30) + "\n"
	got := Split("a.md", content, small)

	if len(got) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(got), got)
	}
	if !strings.Contains(got[0].Text, "# a comment, not a heading") {
		t.Errorf("the code block was lost: %q", got[0].Text)
	}
}

func TestLongSectionIsSplitAtParagraphs(t *testing.T) {
	var parts []string
	parts = append(parts, "# Long")
	for i := 0; i < 5; i++ {
		parts = append(parts, words(100))
	}
	got := Split("a.md", strings.Join(parts, "\n\n"), Options{MaxWords: 250, MinWords: 10})

	if len(got) != 3 {
		t.Fatalf("got %d chunks, want 3", len(got))
	}
	wantIDs := []string{"a.md#long", "a.md#long~2", "a.md#long~3"}
	for i, c := range got {
		if c.ID != wantIDs[i] {
			t.Errorf("chunk %d ID = %q, want %q", i, c.ID, wantIDs[i])
		}
		if n := len(strings.Fields(c.Text)); n > 250 {
			t.Errorf("chunk %d has %d words, want at most 250", i, n)
		}
	}
}

func TestCodeBlockIsNeverSplit(t *testing.T) {
	block := "```go\n" + words(200) + "\n\n" + words(200) + "\n```"
	content := "# Code\n\nIntro text.\n\n" + block + "\n"
	got := Split("a.md", content, Options{MaxWords: 100, MinWords: 5})

	found := false
	for _, c := range got {
		if strings.Contains(c.Text, block) {
			found = true
		}
	}
	if !found {
		t.Errorf("the code block is not whole in any chunk: %+v", got)
	}
}

func TestSmallSectionIsMergedForward(t *testing.T) {
	content := "# A\n\n## B\n\n" + words(50) + "\n"
	got := Split("a.md", content, Options{MaxWords: 300, MinWords: 40})

	if len(got) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(got), got)
	}
	if got[0].ID != "a.md#a" || !strings.Contains(got[0].Text, "## B") {
		t.Errorf("unexpected merged chunk: %+v", got[0])
	}
}

func TestShortLastSectionIsMergedBack(t *testing.T) {
	content := "# A\n\n" + words(100) + "\n\n## B\n\nshort ending\n"
	got := Split("a.md", content, Options{MaxWords: 300, MinWords: 40})

	if len(got) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(got), got)
	}
	if !strings.Contains(got[0].Text, "short ending") {
		t.Errorf("the short last section was lost: %q", got[0].Text)
	}
}

func TestRepeatedHeadingsGetUniqueIDs(t *testing.T) {
	content := "## Usage\n\n" + words(50) + "\n\n## Usage\n\n" + words(50) + "\n"
	got := Split("a.md", content, small)

	if len(got) != 2 || got[0].ID != "a.md#usage" || got[1].ID != "a.md#usage-1" {
		t.Errorf("unexpected IDs: %+v", got)
	}
}

func TestTextBeforeFirstHeadingKeepsTheFileAsID(t *testing.T) {
	got := Split("a.md", words(50)+"\n\n# Later\n\n"+words(50)+"\n", small)

	if len(got) != 2 || got[0].ID != "a.md" {
		t.Errorf("unexpected chunks: %+v", got)
	}
}

func TestSplitIsDeterministic(t *testing.T) {
	content := "# A\n\n" + words(400) + "\n\n## B\n\n" + words(60) + "\n"
	a := Split("a.md", content, DefaultOptions)
	b := Split("a.md", content, DefaultOptions)

	if !reflect.DeepEqual(a, b) {
		t.Error("the same input gave different chunks")
	}
}

func TestEmptyInputGivesNoChunks(t *testing.T) {
	if got := Split("a.md", "\n\n  \n", small); len(got) != 0 {
		t.Errorf("got %+v, want no chunks", got)
	}
}

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Metrics configuration":   "metrics-configuration",
		"Using `kubectl` (v1)":    "using-kubectl-v1",
		"  Spaces   everywhere  ": "spaces-everywhere",
		"snake_case and-hyphens":  "snake-case-and-hyphens",
		"???":                     "",
		"Step 2: Create the CRD!": "step-2-create-the-crd",
	}
	for in, want := range tests {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadCorpus(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.md", "# A\n\n"+words(50)+"\n")
	write("sub/b.md", "# B\n\n"+words(50)+"\n")
	write("files.txt", "# comment\n\na.md\nsub/b.md\n")

	got, err := LoadCorpus(dir, filepath.Join(dir, "files.txt"), small)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a.md#a" || got[1].ID != "sub/b.md#b" {
		t.Errorf("unexpected chunks: %+v", got)
	}
}

func TestLoadCorpusReportsAMissingFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "files.txt"), []byte("nope.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCorpus(dir, filepath.Join(dir, "files.txt"), small); err == nil {
		t.Error("want an error for a file that is not there")
	}
}

// The real corpus is fetched by scripts/fetch-corpus.sh; without it this test is skipped.
func TestRealCorpus(t *testing.T) {
	src := filepath.Join("..", "..", "corpus", "kubebuilder", "docs", "book", "src")
	manifest := filepath.Join("..", "..", "corpus", "files.txt")
	if _, err := os.Stat(src); err != nil {
		t.Skip("corpus not fetched; run scripts/fetch-corpus.sh")
	}

	chunks, err := LoadCorpus(src, manifest, DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	ids := map[string]bool{}
	for _, c := range chunks {
		if ids[c.ID] {
			t.Errorf("duplicate chunk ID %q", c.ID)
		}
		ids[c.ID] = true
		if strings.Contains(c.Text, "{{#") {
			t.Errorf("directive left in %s", c.ID)
		}
		if strings.TrimSpace(c.Text) == "" {
			t.Errorf("empty chunk %s", c.ID)
		}
	}
}
