package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

func writeSet(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRejectsBadFiles(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string // part of the error message
	}{
		{"not JSON", `nope`, "decode"},
		{"unknown key", `{"questions":[{"id":"a","kind":"off-topic","question":"x","extra":1}]}`, "unknown field"},
		{"no questions", `{"questions":[]}`, "no questions"},
		{"no id", `{"questions":[{"kind":"off-topic","question":"x"}]}`, "no id"},
		{"duplicate id", `{"questions":[{"id":"a","kind":"off-topic","question":"x"},{"id":"a","kind":"off-topic","question":"y"}]}`, "duplicate"},
		{"empty question", `{"questions":[{"id":"a","kind":"off-topic","question":"  "}]}`, "empty question"},
		{"unknown kind", `{"questions":[{"id":"a","kind":"easy","question":"x"}]}`, "kind"},
		{"answerable without evidence", `{"questions":[{"id":"a","kind":"answerable","question":"x"}]}`, "needs expected"},
		{"evidence without phrase", `{"questions":[{"id":"a","kind":"answerable","question":"x","expected":[{"file":"f.md"}]}]}`, "file and a phrase"},
		{"off-topic with evidence", `{"questions":[{"id":"a","kind":"off-topic","question":"x","expected":[{"file":"f.md","phrase":"p"}]}]}`, "must not list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeSet(t, tt.content))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestSupports(t *testing.T) {
	q := Question{Expected: []Evidence{
		{File: "a.md", Phrase: "alpha"},
		{File: "b.md", Phrase: "beta"},
	}}
	tests := []struct {
		name  string
		chunk retrieval.Chunk
		want  bool
	}{
		{"first evidence", retrieval.Chunk{File: "a.md", Text: "some alpha text"}, true},
		{"second evidence", retrieval.Chunk{File: "b.md", Text: "beta"}, true},
		{"right phrase, wrong file", retrieval.Chunk{File: "c.md", Text: "alpha"}, false},
		{"right file, phrase missing", retrieval.Chunk{File: "a.md", Text: "beta only"}, false},
		{"phrase of the other file", retrieval.Chunk{File: "a.md", Text: "beta"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := q.Supports(tt.chunk); got != tt.want {
				t.Errorf("Supports = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShouldAnswer(t *testing.T) {
	for kind, want := range map[string]bool{Answerable: true, NearMiss: false, OffTopic: false} {
		if got := (Question{Kind: kind}).ShouldAnswer(); got != want {
			t.Errorf("ShouldAnswer for %s = %v, want %v", kind, got, want)
		}
	}
}

const questionsPath = "../../eval/questions.json"

func TestQuestionFile(t *testing.T) {
	s, err := Load(questionsPath)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, q := range s.Questions {
		counts[q.Kind]++
	}
	if len(s.Questions) != 27 || counts[Answerable] != 18 || counts[NearMiss] != 5 || counts[OffTopic] != 4 {
		t.Errorf("counts = %v over %d questions, want 18 answerable, 5 near-miss, 4 off-topic", counts, len(s.Questions))
	}
}

// Every expected phrase must be found in a chunk of the real corpus, at the
// default chunk size and at half of it. Without the fetched corpus the test is
// skipped.
func TestEvidenceExistsInTheCorpus(t *testing.T) {
	src := filepath.Join("..", "..", "corpus", "kubebuilder", "docs", "book", "src")
	manifest := filepath.Join("..", "..", "corpus", "files.txt")
	if _, err := os.Stat(src); err != nil {
		t.Skip("corpus not fetched; run scripts/fetch-corpus.sh")
	}
	s, err := Load(questionsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, opt := range []retrieval.Options{
		retrieval.DefaultOptions,
		{MaxWords: retrieval.DefaultOptions.MaxWords / 2, MinWords: retrieval.DefaultOptions.MinWords},
	} {
		chunks, err := retrieval.LoadCorpus(src, manifest, opt)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range s.Questions {
			if !q.ShouldAnswer() {
				continue
			}
			for _, e := range q.Expected {
				one := Question{Expected: []Evidence{e}}
				found := false
				for _, c := range chunks {
					if one.Supports(c) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("%s (max %d words): no chunk of %s contains %q", q.ID, opt.MaxWords, e.File, e.Phrase)
				}
			}
		}
	}
}
