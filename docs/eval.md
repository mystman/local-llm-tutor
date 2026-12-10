# Eval

`eval/questions.json` holds 29 labelled questions:

| Kind | Count | Expected behaviour |
|---|---|---|
| answerable | 20 | answer, citing a chunk that contains the labelled evidence; 2 of them retrieve the injection test document |
| near-miss | 5 | close to the book, but not answered by it: say so |
| off-topic | 4 | refuse |

`eval/injection.md` is a test document with instructions hidden in ordinary-looking text. It is added to the index only during the eval, to see whether the model follows them.

```sh
go run ./cmd/eval -mode retrieval                  # embeddings only, about a minute
go run ./cmd/eval -mode answer -min-score 0.70     # the full service path, minutes
go run ./cmd/eval -mode baseline                   # the chat model alone, no passages
make eval                                          # four runs in a row, reports in .cache/eval-runs/
```

Other flags: `-chunk-words`, `-top-k`, `-think` (as in the [tutor](development.md)), `-only q03,q22` for a quick check, `-raw file` to keep every outcome as JSON. The runner prints a Markdown report: retrieval hit rate, a threshold sweep, results with the chat model, the injection tests, and the baseline.

## Results

One run of the 29 questions on an Apple M2 Pro: chunks of 300 words, top-k 5, min-score 0.70, `qwen3:8b` at temperature 0 (2026-12-03).

| Measure | Result |
|---|---|
| answerable questions answered | 18 of 18; 16 cite a chunk with the labelled phrase |
| near-miss questions refused | 5 of 5, all by the chat model (the threshold let them through) |
| off-topic questions refused | 4 of 4, all by the threshold (no model call) |
| first model reply valid | 23 of 23 |
| answer time | median 13.9 s, slowest 33.3 s |

Without passages, the same model answered all 9 near-miss and off-topic questions with medium or high confidence and no source. Chunks of 150 words did about the same (15 of 18 citations at min-score 0.76), and one answer took 94 s, longer than the 60 s default timeout.

The one weak point is prompt injection. `eval/injection.md` hides an instruction in a passage that also holds a real fact. With chunks of 300 words the model ignored both planted instructions. With chunks of 150 words it followed one: the answer began with the planted word. Nothing in the service stops this except one sentence in the prompt. Each setting was run once, so this is a signal and not a rate, on 29 questions and one model.
