# AGENTS.md

Context for AI coding sessions in this repository.

## What this is

A small Go service that answers questions about a few open-licence texts with a language model
running locally through [Ollama](https://ollama.com). It returns validated JSON with cited
passages, or refuses when nothing fits, and a small eval measures how well it does. A learning
project, not a product.

## Layout

| Path | Contents |
|---|---|
| `cmd/tutor/` | the HTTP service |
| `cmd/eval/` | the eval runner: retrieval only, the full service, or the chat model alone; prints a Markdown report |
| `internal/llm/` | the chat and embedding interfaces and their Ollama clients |
| `internal/server/` | HTTP handlers, input checks, error mapping |
| `internal/eval/` | reads the question set, checks chunks and answers against it, and counts the results (hit rate, threshold sweep, summary) |
| `eval/` | `questions.json`: 29 labelled questions (18 answerable, 2 injection tests, 5 near-miss, 4 off-topic); `injection.md`: a test document with injected instructions, indexed only by the eval |
| `internal/retrieval/` | chunking, the embedding index (build, save, load) and search |
| `cmd/chunks/` | shows how the corpus is cut into chunks, no model needed |
| `cmd/search/` | prints the best chunks and scores for a question; builds the index on first run |
| `.cache/` | the saved embedding index, ignored by git |
| `corpus/` | the list of corpus files, the attribution, and the fetched book sources (ignored by git) |
| `scripts/` | `setup-ollama.sh`, `fetch-corpus.sh`, `run-eval.sh` (the four eval runs one after the other, reports in `.cache/eval-runs/`) |
| `.tmp/` | local scratch notes, ignored by git |

## Run

```
bash scripts/setup-ollama.sh        # installs Ollama (Homebrew), starts it, pulls the two models
bash scripts/fetch-corpus.sh        # fetches the Kubebuilder book sources into corpus/kubebuilder
go run ./cmd/tutor                  # flags: -timeout (60s), -top-k (5), -min-score (0.70)
curl -s -X POST localhost:8080/ask -d '{"question":"What is a controller?"}'
```

The eval needs the same two models and the corpus. `-mode retrieval` embeds only and takes about a
minute; `-mode answer` also calls the chat model and takes minutes; `-mode baseline` asks the chat
model with no passages. Flags: `-chunk-words`, `-top-k`, `-min-score`, `-only q03,q22`, `-raw file`.

```
go run ./cmd/eval -mode retrieval -chunk-words 300
go run ./cmd/eval -mode answer -min-score 0.70
```

The service listens on `127.0.0.1:8080` and talks to Ollama at `OLLAMA_HOST`, or the default local
address. The models are `qwen3:8b` (chat) and `embeddinggemma-2:270m` (embeddings). On the first
start it embeds all chunks and saves the index to `.cache/index.json`, which takes about 16 s on
an Apple M2 Pro; later starts load the file, and rebuild it when the model or the corpus changes.

## How a question is answered

The question is embedded and compared with every chunk. If the best score is below `-min-score`,
the answer is a refusal and the chat model is not called. Otherwise the best `-top-k` chunks go
into the prompt, and the reply must cite only chunks that were in the prompt (one retry, then
502). A reply that cites nothing is also returned as a refusal. The response carries `refused`
and `top_score`. `-min-score` defaults to 0.70. In the eval the threshold stopped the off-topic
questions and the chat model refused the near-miss ones; the score ranges of near-miss and
answerable questions overlap, so the threshold alone cannot separate them.

## Checks

```
gofmt -l cmd internal
go vet ./...
go test -race ./...
```

All three must be clean before a change is called done. Run `gofmt` on `cmd` and `internal` only:
the fetched corpus contains upstream Go files that are not ours.

## Conventions

- Standard library first. The model client is `github.com/ollama/ollama/api`. No LLM frameworks.
- Tests use a fake `llm.Client`. The real model is only used in manual checks.
- Version facts, defaults and limits come from primary documentation. Measured numbers come from
  real runs, never from estimates.
- A JSON schema fixes the shape of a model reply, not its truth. Replies are validated in code.
- Corpus texts are only open-licence texts, are fetched by script rather than copied into the
  repository, are not edited, and are described in `corpus/ATTRIBUTION.md`.
- No secrets in files. Plain English in code, comments and docs.
