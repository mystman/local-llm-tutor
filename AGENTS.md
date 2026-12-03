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
| `internal/llm/` | the model interface and the Ollama client |
| `internal/server/` | HTTP handlers, input checks, error mapping |
| `internal/retrieval/` | chunking, embedding index, search (planned) |
| `corpus/` | source texts, kept unmodified, with licence and attribution |
| `.tmp/` | local scratch notes, ignored by git |

## Run

```
ollama pull qwen3:8b
ollama pull embeddinggemma-2:270m   # needed once retrieval is added
go run ./cmd/tutor                  # flag: -timeout (default 60s)
curl -s -X POST localhost:8080/ask -d '{"question":"What is a controller?"}'
```

The service listens on `127.0.0.1:8080` and talks to Ollama at `OLLAMA_HOST`, or the default local
address.

## Checks

```
gofmt -l .
go vet ./...
go test -race ./...
```

All three must be clean before a change is called done.

## Conventions

- Standard library first. The model client is `github.com/ollama/ollama/api`. No LLM frameworks.
- Tests use a fake `llm.Client`. The real model is only used in manual checks.
- Version facts, defaults and limits come from primary documentation. Measured numbers come from
  real runs, never from estimates.
- A JSON schema fixes the shape of a model reply, not its truth. Replies are validated in code.
- Corpus files are only open-licence texts, are not edited, and are listed in
  `corpus/ATTRIBUTION.md`.
- No secrets in files. Plain English in code, comments and docs.
