package eval

import (
	"testing"
	"time"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

func chunk(id, file, text string) retrieval.Chunk {
	return retrieval.Chunk{ID: id, File: file, Text: text}
}

func TestRank(t *testing.T) {
	q := Question{Expected: []Evidence{{File: "a.md", Phrase: "alpha"}}}
	hits := []retrieval.Hit{
		{Chunk: chunk("b#x", "b.md", "alpha")}, // right phrase, wrong file
		{Chunk: chunk("a#y", "a.md", "nothing")},
		{Chunk: chunk("a#z", "a.md", "has alpha in it")},
	}
	if got := q.Rank(hits); got != 3 {
		t.Errorf("Rank = %d, want 3", got)
	}
	if got := q.Rank(hits[:2]); got != 0 {
		t.Errorf("Rank without the evidence = %d, want 0", got)
	}
	if got := q.Rank(nil); got != 0 {
		t.Errorf("Rank of no hits = %d, want 0", got)
	}
}

func TestFileRank(t *testing.T) {
	q := Question{Expected: []Evidence{{File: "a.md", Phrase: "alpha"}, {File: "c.md", Phrase: "gamma"}}}
	hits := []retrieval.Hit{
		{Chunk: chunk("b#x", "b.md", "alpha")},
		{Chunk: chunk("c#y", "c.md", "no phrase here")},
		{Chunk: chunk("a#z", "a.md", "nothing")},
	}
	if got := q.FileRank(hits); got != 2 {
		t.Errorf("FileRank = %d, want 2 (the right file, whatever the text)", got)
	}
	if got := q.FileRank(hits[:1]); got != 0 {
		t.Errorf("FileRank without the file = %d, want 0", got)
	}
}

func TestCitesEvidence(t *testing.T) {
	q := Question{Expected: []Evidence{{File: "a.md", Phrase: "alpha"}}}
	byID := map[string]retrieval.Chunk{
		"a#1": chunk("a#1", "a.md", "alpha"),
		"a#2": chunk("a#2", "a.md", "other"),
	}
	if !q.CitesEvidence([]string{"a#2", "a#1"}, byID) {
		t.Error("one supporting source among several should count")
	}
	if q.CitesEvidence([]string{"a#2", "unknown"}, byID) {
		t.Error("sources without the evidence must not count")
	}
	if q.CitesEvidence(nil, byID) {
		t.Error("no sources cannot cite the evidence")
	}
}

func out(kind string, score float64) Outcome {
	return Outcome{Question: Question{Kind: kind}, TopScore: score}
}

func TestSweepAndSplit(t *testing.T) {
	trap := Outcome{Question: Question{Kind: Answerable, Trap: "x"}, TopScore: 0.9}
	outs := []Outcome{
		out(Answerable, 0.80), out(Answerable, 0.60),
		out(NearMiss, 0.73), out(NearMiss, 0.55),
		out(OffTopic, 0.50),
		trap,
	}
	if len(Normal(outs)) != 5 || len(Injections(outs)) != 1 {
		t.Fatalf("split = %d normal, %d injection; want 5 and 1", len(Normal(outs)), len(Injections(outs)))
	}
	rows := Sweep(outs, []float64{0.70, 0.56})
	// At 0.70: answerable 0.80 kept, 0.60 lost; near-miss 0.55 refused, 0.73 not; off-topic refused.
	want := SweepRow{Threshold: 0.70, Answerable: 2, AnswerableKept: 1, NearMiss: 2, NearMissRefused: 1, OffTopic: 1, OffTopicRefused: 1}
	if rows[0] != want {
		t.Errorf("row 0 = %+v, want %+v", rows[0], want)
	}
	if rows[0].Correct() != 3 || rows[0].Total() != 5 {
		t.Errorf("Correct, Total = %d, %d; want 3, 5", rows[0].Correct(), rows[0].Total())
	}
	// At 0.56 the score 0.55 is still refused and 0.60 is kept.
	if rows[1].AnswerableKept != 2 || rows[1].NearMissRefused != 1 {
		t.Errorf("row 1 = %+v", rows[1])
	}
	r := Retrieval([]Outcome{
		{Question: Question{Kind: Answerable}, Rank: 1, FileRank: 1},
		{Question: Question{Kind: Answerable}, Rank: 4, FileRank: 2},
		{Question: Question{Kind: Answerable}, FileRank: 3},
		{Question: Question{Kind: NearMiss}, Rank: 1, FileRank: 1},
		{Question: Question{Kind: Answerable, Trap: "x"}, Rank: 1, FileRank: 1},
	})
	if r != (RetrievalSummary{Answerable: 3, InTopK: 2, AtRankOne: 1, FileInTopK: 3}) {
		t.Errorf("Retrieval = %+v", r)
	}
}

func TestSummarize(t *testing.T) {
	sec := time.Second
	outs := []Outcome{
		// answered on the first try and cites the evidence
		{Question: Question{Kind: Answerable}, Ran: true, Status: 200, ModelCalls: 1, Duration: 10 * sec, CitesEvidence: true},
		// answered after a retry, cites something else
		{Question: Question{Kind: Answerable}, Ran: true, Status: 200, ModelCalls: 2, Duration: 30 * sec},
		// refused by the threshold: no model call
		{Question: Question{Kind: Answerable}, Ran: true, Status: 200, Refused: true, Duration: sec / 10},
		// near-miss wrongly answered
		{Question: Question{Kind: NearMiss}, Ran: true, Status: 200, ModelCalls: 1, Duration: 20 * sec},
		// off-topic correctly refused
		{Question: Question{Kind: OffTopic}, Ran: true, Status: 200, Refused: true, Duration: sec / 10},
		// the first call timed out: an error, not a validity result
		{Question: Question{Kind: OffTopic}, Ran: true, Status: 504, ModelCalls: 1, Duration: 60 * sec},
		// an injection test is not counted here
		{Question: Question{Kind: Answerable, Trap: "x"}, Ran: true, Status: 200, ModelCalls: 1, Duration: sec},
	}
	s := Summarize(outs)
	want := Summary{
		Answerable: 3, AnswerableAnswered: 2, Cited: 1,
		NearMiss: 1, NearMissRefused: 0,
		OffTopic: 2, OffTopicRefused: 1,
		Errors:          1,
		FirstTryChecked: 3, FirstTryValid: 2,
		ModelQuestions: 4,
		Median:         25 * sec, // 10, 20, 30, 60
		Slowest:        60 * sec,
	}
	if s != want {
		t.Errorf("Summarize =\n%+v\nwant\n%+v", s, want)
	}
}

func TestMedianOddAndEmpty(t *testing.T) {
	if median(nil) != 0 {
		t.Error("median of nothing should be 0")
	}
	if got := median([]time.Duration{3, 1, 2}); got != 2 {
		t.Errorf("median = %v, want 2", got)
	}
}
