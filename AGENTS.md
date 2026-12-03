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
| `cmd/eval/` | the eval runner (planned) |
| `internal/llm/` | the chat and embedding interfaces and their Ollama clients |
| `internal/server/` | HTTP handlers, input checks, error mapping |
| `internal/retrieval/` | chunking, the embedding index (build, save, load) and search; the service does not use it yet |
| `cmd/chunks/` | shows how the corpus is cut into chunks, no model needed |
| `cmd/search/` | prints the best chunks and scores for a question; builds the index on first run |
| `.cache/` | the saved embedding index, ignored by git |
| `corpus/` | the list of corpus files, the attribution, and the fetched book sources (ignored by git) |
| `scripts/` | `setup-ollama.sh`, `fetch-corpus.sh` |
| `.tmp/` | local scratch notes, ignored by git |

## Run

```
bash scripts/setup-ollama.sh        # installs Ollama (Homebrew), starts it, pulls the two models
bash scripts/fetch-corpus.sh        # fetches the Kubebuilder book sources into corpus/kubebuilder
go run ./cmd/tutor                  # flag: -timeout (default 60s)
curl -s -X POST localhost:8080/ask -d '{"question":"What is a controller?"}'
```

The service listens on `127.0.0.1:8080` and talks to Ollama at `OLLAMA_HOST`, or the default local
address. The models are `qwen3:8b` (chat) and `embeddinggemma-2:270m` (embeddings, used once
retrieval is added).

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
