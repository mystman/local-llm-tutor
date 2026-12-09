# local-llm-tutor

A small Go service that answers questions about the
[Kubebuilder book](https://book.kubebuilder.io) with a language model running locally through
[Ollama](https://ollama.com). Every answer comes back as validated JSON with the IDs of the
passages it rests on, or as a refusal when the book has nothing that fits. A small eval measures
how well this works.

This is a learning project: a way to try retrieval, structured output and evals end to end on a
laptop, with no cloud model and no LLM framework. It is not a product.

## How it works

```mermaid
flowchart LR
  Q["POST /ask"] --> E["embed the question"]
  E --> S["compare with every chunk<br/>(dot product)"]
  S -->|best score below -min-score| R["refusal,<br/>chat model not called"]
  S -->|otherwise| P["prompt: top-k chunks with IDs<br/>+ JSON schema"]
  P --> M["qwen3:8b<br/>(Ollama, temperature 0)"]
  M --> V{"valid JSON?<br/>cites only chunks<br/>from the prompt?"}
  V -->|yes| A["answer + sources"]
  V -->|no, once| M
  V -->|no, twice| X["502"]
```

A question is embedded and compared with the book's chunks. When nothing scores high enough, the service refuses without calling the chat model; otherwise the best chunks go into the prompt, and the reply must be JSON that cites only those chunks. The steps, the parts around the service, and the decisions behind them are in [docs/architecture.md](docs/architecture.md).

## Requirements

- Go 1.27.4 or later.
- Ollama, with `qwen3:8b` (5.2 GB) and `embeddinggemma-2:270m` (under 0.4 GB).
- git, to fetch the corpus.
- Podman, only for the optional PostgreSQL store and the Kind cluster.
- kind and kubectl, only for the optional Kind cluster.
- make, optional: the `Makefile` gives the commands below short names (GNU Make 3.81, as on macOS, is enough).

Developed and measured on an Apple M2 Pro with 32 GB of memory. Other machines that run Ollama
should work, but none were tried.

## Quick start

```sh
make ollama     # installs Ollama with Homebrew if missing, pulls both models; start the server first in another terminal (the script prints the command)
make corpus     # fetches the Kubebuilder book sources at a pinned commit
make run        # go run ./cmd/tutor, listens on 127.0.0.1:8080
```

`make` alone lists every target. Each one runs one script from `scripts/` or one Go command, so the scripts and commands also work without make.

```sh
curl -s -X POST localhost:8080/ask -d '{"question":"What is a controller?"}'
```

Or open `http://127.0.0.1:8080/` in a browser: a form that asks through `/jobs` (see [docs/api.md](docs/api.md)) and shows how long the answer takes. With `-store pg`, fill in the Tenant field.

The first start embeds all chunks, which took about 16 seconds on the machine above. Ollama is
reached at `OLLAMA_HOST`, or at its default local address.

The flags of `cmd/tutor`, the inspection tools and the checks are in [docs/development.md](docs/development.md).

## Documentation

| Page | Contents |
|---|---|
| [docs/architecture.md](docs/architecture.md) | the parts and how a question flows through them, trust boundaries, decisions and their costs, the layout of the repository |
| [docs/api.md](docs/api.md) | `/ask`, `/jobs`, the probes, status codes |
| [docs/postgres.md](docs/postgres.md) | the optional PostgreSQL store with two tenants kept apart by row-level security |
| [docs/kind.md](docs/kind.md) | the optional Kind cluster with sign-in through Dex |
| [docs/observability.md](docs/observability.md) | traces and token counts per tenant with OpenTelemetry, the Grafana dashboard, a hosted-model cost estimate |
| [docs/eval.md](docs/eval.md) | the 29 labelled questions, how to run the eval, the full results |
| [docs/development.md](docs/development.md) | flags, tools, checks |

## Results

One eval run of the 29 questions on an Apple M2 Pro: chunks of 300 words, top-k 5, min-score 0.70, `qwen3:8b` at temperature 0 (2026-12-03).

| Measure | Result |
|---|---|
| answerable questions answered | 18 of 18; 16 cite a chunk with the labelled phrase |
| near-miss questions refused | 5 of 5, all by the chat model (the threshold let them through) |
| off-topic questions refused | 4 of 4, all by the threshold (no model call) |
| first model reply valid | 23 of 23 |
| answer time | median 13.9 s, slowest 33.3 s |

The weak point is prompt injection: with chunks of 150 words the model once followed an instruction planted in a passage. Details and the other runs: [docs/eval.md](docs/eval.md).

## Roadmap

Planned extensions (pgvector, long calls as jobs, a web form, Kind, sign-in with Dex, token usage and traces, an MCP server) are in
[ROADMAP.md](ROADMAP.md).

## Licence

The code is under the [Apache License 2.0](LICENSE).

The corpus is the Kubebuilder book, also Apache License 2.0. It is not included here:
`scripts/fetch-corpus.sh` downloads it at a pinned commit, and `corpus/ATTRIBUTION.md` describes
what is used. This project is not affiliated with, or endorsed by, the Kubebuilder authors.
