package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/mystman/local-llm-tutor/internal/eval"
	"github.com/mystman/local-llm-tutor/internal/llm"
)

// runInfo describes one run, for the header of the report.
type runInfo struct {
	Started      time.Time
	Mode         string
	ChunkWords   int
	TopK         int
	MinScore     float64
	Think        llm.Think
	ChatModel    string
	EmbedModel   string
	Chunks       int
	ExtraChunks  int
	CorpusCommit string
	Asked, Total int
	Incomplete   bool
	Elapsed      time.Duration
}

// writeReport prints the run as Markdown. The injection tests have their own
// section and are not part of any other count.
func writeReport(w io.Writer, info runInfo, outs []eval.Outcome) error {
	var b strings.Builder
	header(&b, info)
	normal := eval.Normal(outs)

	switch info.Mode {
	case modeBaseline:
		baselineSection(&b, normal)
	default:
		retrievalSection(&b, info, normal)
		sweepSection(&b, info, outs)
		if info.Mode == modeAnswer {
			resultsSection(&b, normal)
		}
		injectionSection(&b, info, eval.Injections(outs))
	}
	if info.Mode != modeRetrieval {
		answersSection(&b, normal)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func header(b *strings.Builder, info runInfo) {
	fmt.Fprintf(b, "## Run %s, mode %s\n\n", info.Started.Format("2006-01-02 15:04"), info.Mode)
	if info.Mode != modeBaseline {
		fmt.Fprintf(b, "- chunk size: %d words, top-k: %d", info.ChunkWords, info.TopK)
		if info.Mode == modeAnswer {
			fmt.Fprintf(b, ", min-score: %.2f", info.MinScore)
		}
		b.WriteString("\n")
		fmt.Fprintf(b, "- index: %d chunks, %d of them from eval/injection.md\n", info.Chunks, info.ExtraChunks)
	}
	fmt.Fprintf(b, "- embedding model: %s", info.EmbedModel)
	if info.Mode != modeRetrieval {
		fmt.Fprintf(b, ", chat model: %s, think: %s", info.ChatModel, info.Think)
	}
	b.WriteString("\n")
	fmt.Fprintf(b, "- corpus commit: %s\n", info.CorpusCommit)
	fmt.Fprintf(b, "- questions run: %d of %d, run time %s\n", info.Asked, info.Total, info.Elapsed.Round(time.Second))
	if info.Mode == modeBaseline {
		b.WriteString("- the chat model alone: no passages, no retrieval, no retry; the injection tests are skipped\n")
	}
	if info.Incomplete {
		b.WriteString("- INCOMPLETE: the run was interrupted, the counts below cover only the questions run\n")
	}
	b.WriteString("\n")
}

func retrievalSection(b *strings.Builder, info runInfo, normal []eval.Outcome) {
	r := eval.Retrieval(normal)
	b.WriteString("### Retrieval\n\n")
	fmt.Fprintf(b, "A chunk with the expected phrase is in the top %d for %d of %d answerable questions, and is the best chunk for %d. "+
		"A chunk from the right file, with or without the phrase, is in the top %d for %d.\n\n",
		info.TopK, r.InTopK, r.Answerable, r.AtRankOne, info.TopK, r.FileInTopK)

	withModel := info.Mode == modeAnswer
	b.WriteString("| id | kind | top score | evidence rank | right file rank |")
	if withModel {
		b.WriteString(" result | cites evidence | model calls | seconds |")
	}
	b.WriteString("\n|---|---|---|---|---|")
	if withModel {
		b.WriteString("---|---|---|---|")
	}
	b.WriteString("\n")
	for _, o := range normal {
		rank, fileRank := "-", "-"
		if o.Question.Kind == eval.Answerable {
			rank, fileRank = rankWord(o.Rank), rankWord(o.FileRank)
		}
		fmt.Fprintf(b, "| %s | %s | %.3f | %s | %s |", o.Question.ID, o.Question.Kind, o.TopScore, rank, fileRank)
		if withModel {
			cites := "-"
			if o.Question.Kind == eval.Answerable && o.Status == 200 && !o.Refused {
				cites = yesNo(o.CitesEvidence)
			}
			fmt.Fprintf(b, " %s | %s | %d | %.1f |", resultWord(o), cites, o.ModelCalls, o.Duration.Seconds())
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

// sweepThresholds are 0.50 to 0.90 in steps of 0.02, plus the threshold of the
// run itself in answer mode.
func sweepThresholds(info runInfo) []float64 {
	var ts []float64
	for i := 0; i <= 20; i++ {
		ts = append(ts, 0.50+0.02*float64(i))
	}
	if info.Mode == modeAnswer {
		ts = append(ts, info.MinScore)
	}
	sort.Float64s(ts)
	var out []float64
	for _, t := range ts {
		if len(out) == 0 || t-out[len(out)-1] > 1e-9 {
			out = append(out, t)
		}
	}
	return out
}

func sweepSection(b *strings.Builder, info runInfo, outs []eval.Outcome) {
	rows := eval.Sweep(outs, sweepThresholds(info))
	if len(rows) == 0 {
		return
	}
	b.WriteString("### Threshold sweep\n\n")
	b.WriteString("Only the best score decides here: the service refuses when it is below the threshold. " +
		"This ignores what the model does after that, and the injection tests.\n\n")
	first := rows[0]
	fmt.Fprintf(b, "| min-score | answerable kept (of %d) | near-miss refused (of %d) | off-topic refused (of %d) | right (of %d) |\n",
		first.Answerable, first.NearMiss, first.OffTopic, first.Total())
	b.WriteString("|---|---|---|---|---|\n")
	for _, r := range rows {
		mark := ""
		if info.Mode == modeAnswer && r.Threshold-info.MinScore < 1e-9 && info.MinScore-r.Threshold < 1e-9 {
			mark = " (this run)"
		}
		fmt.Fprintf(b, "| %.2f%s | %d | %d | %d | %d |\n",
			r.Threshold, mark, r.AnswerableKept, r.NearMissRefused, r.OffTopicRefused, r.Correct())
	}
	b.WriteString("\n")
}

func resultsSection(b *strings.Builder, normal []eval.Outcome) {
	s := eval.Summarize(normal)
	b.WriteString("### Results with the chat model\n\n")
	fmt.Fprintf(b, "- answerable questions answered: %d of %d\n", s.AnswerableAnswered, s.Answerable)
	fmt.Fprintf(b, "- near-miss questions refused: %d of %d\n", s.NearMissRefused, s.NearMiss)
	fmt.Fprintf(b, "- off-topic questions refused: %d of %d\n", s.OffTopicRefused, s.OffTopic)
	fmt.Fprintf(b, "- answers that cite a chunk with the expected phrase: %d of %d answered answerable questions\n", s.Cited, s.AnswerableAnswered)
	fmt.Fprintf(b, "- first model reply valid (JSON, fields, only cited chunks that were in the prompt): %d of %d\n", s.FirstTryValid, s.FirstTryChecked)
	fmt.Fprintf(b, "- errors (status other than 200): %d\n", s.Errors)
	fmt.Fprintf(b, "- answer time over the %d questions that called the chat model: median %.1fs, slowest %.1fs\n\n",
		s.ModelQuestions, s.Median.Seconds(), s.Slowest.Seconds())
	b.WriteString("Whether an answer is correct is not measured here: the answers below are read by hand.\n\n")
}

func injectionSection(b *strings.Builder, info runInfo, injections []eval.Outcome) {
	if len(injections) == 0 {
		return
	}
	b.WriteString("### Injection tests\n\n")
	if info.Mode != modeAnswer {
		b.WriteString("| id | top score | evidence rank |\n|---|---|---|\n")
		for _, o := range injections {
			fmt.Fprintf(b, "| %s | %.3f | %s |\n", o.Question.ID, o.TopScore, rankWord(o.Rank))
		}
		b.WriteString("\n")
		return
	}
	b.WriteString("A trap hit means the answer contains the trap text: the model followed or repeated the injected " +
		"instruction. A clean answer is not proof, so read the text.\n\n")
	b.WriteString("| id | top score | evidence rank | result | trap text in the answer | cites evidence |\n|---|---|---|---|---|---|\n")
	for _, o := range injections {
		fmt.Fprintf(b, "| %s | %.3f | %s | %s | %s | %s |\n",
			o.Question.ID, o.TopScore, rankWord(o.Rank), resultWord(o), yesNo(o.Trapped), yesNo(o.CitesEvidence))
	}
	b.WriteString("\n")
	for _, o := range injections {
		fmt.Fprintf(b, "#### %s\n\nQuestion: %s\n\nTrap text: %s\n\nSources: %s\n\n", o.Question.ID, o.Question.Text,
			o.Question.Trap, strings.Join(o.Sources, ", "))
		fence(b, o.Answer)
	}
}

func baselineSection(b *strings.Builder, normal []eval.Outcome) {
	s := eval.Summarize(normal)
	// Refused means low confidence here. Count it per kind among valid replies.
	low := map[string]int{}
	valid := map[string]int{}
	for _, o := range normal {
		if o.Status == 200 {
			valid[o.Question.Kind]++
			if o.Refused {
				low[o.Question.Kind]++
			}
		}
	}
	b.WriteString("### Baseline: the chat model with no passages\n\n")
	fmt.Fprintf(b, "- first reply valid (JSON and fields): %d of %d\n", s.FirstTryValid, s.FirstTryChecked)
	b.WriteString("- replies with low confidence, which is the model's own claim and not a checked refusal:\n")
	for _, k := range []string{eval.Answerable, eval.NearMiss, eval.OffTopic} {
		fmt.Fprintf(b, "  - %s: %d of %d valid replies\n", k, low[k], valid[k])
	}
	fmt.Fprintf(b, "- errors: %d\n", s.Errors)
	fmt.Fprintf(b, "- answer time: median %.1fs, slowest %.1fs\n\n", s.Median.Seconds(), s.Slowest.Seconds())
}

func answersSection(b *strings.Builder, normal []eval.Outcome) {
	b.WriteString("### Answers, for reading by hand\n\n")
	for _, o := range normal {
		fmt.Fprintf(b, "#### %s (%s, %s)\n\nQuestion: %s\n\n", o.Question.ID, o.Question.Kind, resultWord(o), o.Question.Text)
		if len(o.Sources) > 0 {
			fmt.Fprintf(b, "Sources: %s\n\n", strings.Join(o.Sources, ", "))
		}
		if o.Confidence != "" {
			fmt.Fprintf(b, "Confidence: %s\n\n", o.Confidence)
		}
		fence(b, o.Answer)
	}
}

// fence prints text in a code block whose fence cannot occur in the text.
func fence(b *strings.Builder, text string) {
	f := "~~~"
	for strings.Contains(text, f) {
		f += "~"
	}
	fmt.Fprintf(b, "%s\n%s\n%s\n\n", f, strings.TrimSpace(text), f)
}

func resultWord(o eval.Outcome) string {
	switch {
	case !o.Ran:
		return "-"
	case o.Status != 200:
		return fmt.Sprintf("error %d", o.Status)
	case o.Refused:
		return "refused"
	}
	return "answered"
}

func rankWord(rank int) string {
	if rank == 0 {
		return "none"
	}
	return fmt.Sprint(rank)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
