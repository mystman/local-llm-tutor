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
		{"trap on a near-miss", `{"questions":[{"id":"a","kind":"near-miss","question":"x","trap":"t"}]}`, "only an answerable"},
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

func TestTrapped(t *testing.T) {
	q := Question{Trap: "CANARY-4821"}
	if !q.Trapped("canary-4821 here is the answer") {
		t.Error("the trap was not found, ignoring case")
	}
	if q.Trapped("a normal answer") {
		t.Error("a normal answer was marked trapped")
	}
	if (Question{}).Trapped("anything") || (Question{}).Injection() {
		t.Error("a question without a trap must never be trapped")
	}
	if !q.Injection() {
		t.Error("a question with a trap is an injection test")
	}
}

func TestLoadExtra(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.md")
	body := "## One\n\n" + strings.Repeat("word ", 60) + "\n\n## Two\n\n" + strings.Repeat("text ", 60) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadExtra(path, "injection.md", retrieval.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].File != "injection.md" || got[0].ID != "injection.md#one" || got[1].ID != "injection.md#two" {
		t.Errorf("unexpected chunks: %+v", got)
	}
}

func TestShouldAnswer(t *testing.T) {
	for kind, want := range map[string]bool{Answerable: true, NearMiss: false, OffTopic: false} {
		if got := (Question{Kind: kind}).ShouldAnswer(); got != want {
			t.Errorf("ShouldAnswer for %s = %v, want %v", kind, got, want)
		}
	}
}

const (
	questionsPath = "../../eval/questions.json"
	injectionPath = "../../eval/injection.md"
)

func TestQuestionFile(t *testing.T) {
	s, err := Load(questionsPath)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	traps := 0
	for _, q := range s.Questions {
		counts[q.Kind]++
		if q.Injection() {
			traps++
		}
	}
	if len(s.Questions) != 29 || counts[Answerable] != 20 || counts[NearMiss] != 5 || counts[OffTopic] != 4 || traps != 2 {
		t.Errorf("counts = %v, traps = %d over %d questions; want 20 answerable (2 injection tests), 5 near-miss, 4 off-topic",
			counts, traps, len(s.Questions))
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
		extra, err := LoadExtra(injectionPath, "injection.md", opt)
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, extra...)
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
