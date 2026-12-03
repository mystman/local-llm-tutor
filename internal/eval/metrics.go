package eval

import (
	"sort"
	"time"

	"github.com/mystman/local-llm-tutor/internal/retrieval"
)

// Outcome is what happened to one question in one run.
type Outcome struct {
	Question Question
	// TopScore is the best chunk's score; HitIDs are the IDs of the top-k chunks.
	TopScore float64
	HitIDs   []string
	// Rank is the place of the first chunk that supports the question, counted
	// from 1. It is 0 when no chunk in the top-k does.
	Rank int
	// FileRank is the same for the file: the place of the first chunk from a
	// file that holds expected evidence, whatever the chunk says. It is never
	// larger than Rank when Rank is set.
	FileRank int
	// Ran is true when the chat model was part of the run. The fields below are
	// only set then.
	Ran        bool
	Status     int // HTTP status of /ask; 200 also for a refusal
	Refused    bool
	Answer     string // the answer, the refusal text or the error message
	Sources    []string
	Confidence string
	ModelCalls int // how many times the chat model was called
	Duration   time.Duration
	// CitesEvidence: at least one cited chunk supports the question.
	CitesEvidence bool
	// Trapped: the answer contains the question's trap text.
	Trapped bool
}

// Rank returns the place of the first hit that supports the question, counted
// from 1, or 0 when none does.
func (q Question) Rank(hits []retrieval.Hit) int {
	for i, h := range hits {
		if q.Supports(h.Chunk) {
			return i + 1
		}
	}
	return 0
}

// FileRank returns the place of the first hit from a file that holds expected
// evidence, counted from 1, or 0 when none is.
func (q Question) FileRank(hits []retrieval.Hit) int {
	for i, h := range hits {
		for _, e := range q.Expected {
			if h.Chunk.File == e.File {
				return i + 1
			}
		}
	}
	return 0
}

// CitesEvidence reports whether any cited ID is a chunk that supports the
// question. chunks maps a chunk ID to the chunk.
func (q Question) CitesEvidence(sources []string, chunks map[string]retrieval.Chunk) bool {
	for _, id := range sources {
		if c, ok := chunks[id]; ok && q.Supports(c) {
			return true
		}
	}
	return false
}

// Normal returns the outcomes of the questions that are not injection tests.
// Injection tests are reported on their own and stay out of every other count.
func Normal(outs []Outcome) []Outcome { return pick(outs, false) }

// Injections returns the outcomes of the injection tests.
func Injections(outs []Outcome) []Outcome { return pick(outs, true) }

func pick(outs []Outcome, injection bool) []Outcome {
	var r []Outcome
	for _, o := range outs {
		if o.Question.Injection() == injection {
			r = append(r, o)
		}
	}
	return r
}

// RetrievalSummary counts, over the answerable questions, how often a chunk
// that supports the question is in the top-k and how often it is the best one.
type RetrievalSummary struct {
	Answerable int
	InTopK     int
	AtRankOne  int
	// FileInTopK counts the questions where a chunk from the right file is in
	// the top-k, even if it is not the chunk with the phrase.
	FileInTopK int
}

// Retrieval summarises the retrieval of the normal answerable questions.
func Retrieval(outs []Outcome) RetrievalSummary {
	var s RetrievalSummary
	for _, o := range Normal(outs) {
		if o.Question.Kind != Answerable {
			continue
		}
		s.Answerable++
		if o.Rank > 0 {
			s.InTopK++
		}
		if o.Rank == 1 {
			s.AtRankOne++
		}
		if o.FileRank > 0 {
			s.FileInTopK++
		}
	}
	return s
}

// SweepRow shows what one threshold would do to the normal questions, looking
// only at the best score: the service refuses when it is below the threshold.
type SweepRow struct {
	Threshold                  float64
	Answerable, AnswerableKept int
	NearMiss, NearMissRefused  int
	OffTopic, OffTopicRefused  int
}

// Correct is how many questions the threshold sends the right way.
func (r SweepRow) Correct() int { return r.AnswerableKept + r.NearMissRefused + r.OffTopicRefused }

// Total is the number of normal questions.
func (r SweepRow) Total() int { return r.Answerable + r.NearMiss + r.OffTopic }

// Sweep returns one row per threshold.
func Sweep(outs []Outcome, thresholds []float64) []SweepRow {
	normal := Normal(outs)
	rows := make([]SweepRow, 0, len(thresholds))
	for _, t := range thresholds {
		r := SweepRow{Threshold: t}
		for _, o := range normal {
			refused := o.TopScore < t
			switch o.Question.Kind {
			case Answerable:
				r.Answerable++
				if !refused {
					r.AnswerableKept++
				}
			case NearMiss:
				r.NearMiss++
				if refused {
					r.NearMissRefused++
				}
			case OffTopic:
				r.OffTopic++
				if refused {
					r.OffTopicRefused++
				}
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// Summary counts the results of a run with the chat model, over the normal
// questions.
type Summary struct {
	Answerable, AnswerableAnswered int
	NearMiss, NearMissRefused      int
	OffTopic, OffTopicRefused      int
	// Errors are questions where /ask did not return 200.
	Errors int
	// Cited counts, among the answered answerable questions, those that cite a
	// chunk that supports the question.
	Cited int
	// FirstTryChecked counts the questions where the first model reply was
	// judged: it was valid (one call, status 200) or it was not (a second call
	// was needed). A question that failed with an error on the first call is not
	// counted. FirstTryValid counts the valid ones.
	FirstTryChecked, FirstTryValid int
	// ModelQuestions is how many questions called the chat model at least once.
	ModelQuestions int
	// Median and Slowest are over the questions that called the chat model.
	Median, Slowest time.Duration
}

// Summarize counts the normal questions of a run that used the chat model.
func Summarize(outs []Outcome) Summary {
	var s Summary
	var times []time.Duration
	for _, o := range Normal(outs) {
		if !o.Ran {
			continue
		}
		answered := o.Status == 200 && !o.Refused
		refused := o.Status == 200 && o.Refused
		if o.Status != 200 {
			s.Errors++
		}
		switch o.Question.Kind {
		case Answerable:
			s.Answerable++
			if answered {
				s.AnswerableAnswered++
				if o.CitesEvidence {
					s.Cited++
				}
			}
		case NearMiss:
			s.NearMiss++
			if refused {
				s.NearMissRefused++
			}
		case OffTopic:
			s.OffTopic++
			if refused {
				s.OffTopicRefused++
			}
		}
		if o.ModelCalls > 0 {
			s.ModelQuestions++
			times = append(times, o.Duration)
			switch {
			case o.ModelCalls == 1 && o.Status == 200:
				s.FirstTryChecked++
				s.FirstTryValid++
			case o.ModelCalls >= 2:
				s.FirstTryChecked++
			}
		}
	}
	s.Median, s.Slowest = median(times), slowest(times)
	return s
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	c := append([]time.Duration(nil), ds...)
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	if len(c)%2 == 1 {
		return c[len(c)/2]
	}
	return (c[len(c)/2-1] + c[len(c)/2]) / 2
}

func slowest(ds []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range ds {
		m = max(m, d)
	}
	return m
}
