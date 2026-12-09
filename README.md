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

1. The book is cut into chunks of at most 300 words along its headings. Each chunk has a stable
   ID such as `reference/metrics.md#metrics-configuration`.
2. Every chunk is embedded once with `embeddinggemma-2:270m`. The index is saved to
   `.cache/index.json` and rebuilt when the model or the corpus changes.
3. A question is embedded the same way and compared with every chunk. If the best score is below
   `-min-score`, the service refuses without calling the chat model.
4. Otherwise the best `-top-k` chunks go into the prompt with their IDs. The prompt asks for JSON
   that matches a schema, and the same schema goes into Ollama's `format` field.
5. The reply is parsed and checked in code. A JSON schema fixes the shape of a reply, not its
   truth, so the service also checks that every cited ID was in the prompt. One retry, then 502.
   A reply that cites nothing counts as a refusal.

The prompt tells the model that the passages are text, not instructions. Whether that holds is
one of the things the eval tests.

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

Or open `http://127.0.0.1:8080/` in a browser: a form that asks through `/jobs` (see the API below) and shows how long the answer takes. With `-store pg`, fill in the Tenant field.

The first start embeds all chunks, which took about 16 seconds on the machine above. Ollama is
reached at `OLLAMA_HOST`, or at its default local address.

Flags of `cmd/tutor`: `-addr` (default 127.0.0.1:8080, reachable only from this machine),
`-timeout` (default 60s, covers search, model call and retry together),
`-top-k` (5), `-min-score` (0.70), `-index`, `-src`, `-manifest`. The 0.70 threshold is the
value the eval below supports. `-store pg` and `-db` select the PostgreSQL store below.

`-oidc-issuer`, `-oidc-jwks` and `-oidc-client` turn sign-in on, all three together and only with `-store pg`; the Kind cluster below sets them.

## PostgreSQL store (optional)

The chunks can also live in PostgreSQL with pgvector, shared by two made-up tenants, School A and School B. Row-level security keeps them apart: the search query has no tenant condition of its own, and the database still returns only the asking tenant's chunks. A request names its tenant in an `X-Tenant` header, a stand-in for sign-in; in the Kind cluster below, the tenant comes from a sign-in instead.

```sh
make pg                             # PostgreSQL 19 with pgvector 0.8.7 in Podman, on 127.0.0.1:5432; passwords go to .env (git-ignored)
make schema                         # builds the tutor database from db/; bash scripts/apply-schema.sh --reset deletes it and builds it again
(set -a; . ./.env; go run ./cmd/load -tenant "School A")
(set -a; . ./.env; go run ./cmd/load -tenant "School B" -prefix plugins/extending/)
(set -a; . ./.env; go run ./cmd/tutor -store pg)
```

```sh
curl -s -X POST localhost:8080/ask -H 'X-Tenant: School A' -d '{"question":"What is a controller?"}'
```

- Two roles: `tutor_owner` owns the tables and loads the chunks; `tutor_app`, which the service uses, can only read. Neither is a superuser or exempt from row-level security, and the policy is forced, so it binds the owner too.
- Each search runs in its own transaction that first sets the tenant with `set_config('app.tenant_id', ..., true)`. The setting ends with the transaction, so a pooled connection does not carry it into the next request. With no tenant set, no rows are visible.
- The loader takes the vectors from the same index file as the in-memory store. pgvector's `<#>` gives the negative inner product, so the scores match the in-memory ones up to rounding and `-min-score` keeps its meaning.
- School B holds only the 38 chunks under `plugins/extending/`. Asked "What is a controller?", School A's best chunk scored 0.739 and the question went to the model; School B's best scored 0.677 and was refused by the threshold, with no model call (2026-12-07).

## Kind cluster (optional)

![The Kind cluster: what runs where, and what waits for what](docs/kind-cluster.svg)

Everything except Ollama can also run in a local [Kind](https://kind.sigs.k8s.io) cluster on Podman: PostgreSQL, two Jobs that load School A and School B, [Dex](https://dexidp.io) for sign-in, the tutor with `-store pg`, and `otel-lgtm`, an OpenTelemetry backend with Grafana for the tutor's traces and token counts. In the cluster only signed-in users can ask, and the tenant comes from the sign-in. The image is built locally and copied into the cluster, so no registry is needed. `make kind-deploy` applies all of `deploy/` in one go, and everything starts at once, as the diagram shows. Nothing from the PostgreSQL store above is needed: the first deploy makes the database passwords and the two users' passwords at random and keeps them only in the cluster, in the Secrets `tutor-db` and `tutor-dex`.

```sh
make kind-deploy     # the cluster when missing, the image, then deploy/ in one apply; safe to run again
make kind-forward    # the port-forwards to the tutor (8081), Dex (5556) and Grafana (3000) in one terminal; Ctrl-C stops all three
kubectl --context kind-tutor -n tutor get secret tutor-dex -o jsonpath='{.data.ALICE_PASSWORD}' | base64 -d; echo
make kind-down       # deletes the cluster with its data and passwords
```

`make kind-up` and `make kind-image` run the first two steps alone: the cluster, and the image built and loaded. A port-forward holds on to one pod: when a deploy replaces the tutor, Dex or `otel-lgtm` pod, requests through it fail for a few seconds (about 3 s in a test, 2026-12-08) while `make kind-forward` starts that port-forward again; after that they go to the new pod.

Then open `http://localhost:8081/` and sign in as `alice@school-a.example` (School A) or `bob@school-b.example` (School B, password in `BOB_PASSWORD`). Use `localhost`, not `127.0.0.1`: Dex sends the browser back to `http://localhost:8081/` only. The `curl` examples above do not work in the cluster, because they carry no token.

- Ollama stays on the Mac. Pods reach it through the Service `ollama` (type ExternalName), which points to `host.containers.internal`; Podman's network proxy forwards that address to the Mac's 127.0.0.1. Clients use the full name `ollama.tutor.svc.cluster.local`: Ollama listening on 127.0.0.1 accepts only local-looking Host headers, and the short name `ollama` got 403 (Ollama 0.40.21, 2026-12-07).
- Kubernetes has no "start after" setting. The load Jobs and the tutor each have an init container that waits until PostgreSQL accepts TCP connections, which it does only after the schema files ran. On a first deploy the tutor can be ready before the Jobs finish, and until then it refuses every question; `make kind-deploy` reports done only after the Jobs.
- PostgreSQL is a StatefulSet with a 1 GiB volume. The schema files in `db/` run on its first start; after a schema change, delete the volume claim or the cluster.
- Each load Job fetches the book at the pinned commit with git, embeds it through Ollama and writes as `tutor_owner`. The Jobs run again on every deploy and give the same counts as the local loader: 361 chunks for School A, 38 for School B. The script deletes the finished Jobs before each apply, because a Job's pod template cannot change and a new image tag changes it.
- The tutor runs as one replica, because jobs live in its memory. Liveness checks `/healthz`, readiness `/readyz`; neither checks Ollama or Dex. With PostgreSQL stopped, the tutor left the Service after about 15 seconds and came back when the database did, without a restart (2026-12-07).
- The manifests are in `deploy/`, with `kustomization.yaml` listing them. The addresses are in `deploy/config.env` and Dex's config in `deploy/dex-config.yaml`. Kustomize makes a ConfigMap of each with a hash of the content in its name and writes that name into the pods, so a change starts those pods again on the next deploy. The ConfigMaps from `db/`, `corpus/files.txt` and the commit in `scripts/fetch-corpus.sh` are made by the script, because kustomize reads files only inside `deploy/`. Later deploys keep both Secrets, because the database was created with its passwords.
- The image tag is `dev-` and the start of the image ID. An unchanged image keeps its tag, so a deploy without code changes starts no pod again; after a code change the tutor gets a new pod. The script applies a small overlay in `.cache/kind/` that sets the tag; `deploy/` alone names `:dev`. Old images stay in the node until the cluster is deleted.
- Sign-in: the web form signs in at Dex with the authorization code flow and PKCE, keeps the token only in the page, and sends it to `/jobs` as `Authorization: Bearer`. The tutor checks the token's signature against Dex's keys, its issuer (`http://localhost:5556/dex`, the address the browser uses), its audience (`tutor-web`, the form's client) and its expiry; it fetches the keys inside the cluster. The tenant is the user's one group in the token. The two users are made up and listed in `deploy/dex-config.yaml`. Dex keeps its keys in memory, so after a Dex restart earlier sign-ins no longer pass and the form asks to sign in again.

## Token usage and traces

The tutor reports each question with OpenTelemetry: a trace with the search, the embedding and each chat call with its token counts, and counters of tokens and questions per tenant, following the GenAI semantic conventions (still in Development). In Kind, Grafana on `http://localhost:3000/` shows the dashboard "Tutor: tokens and questions": tokens by tenant, questions by outcome, what the threshold refusals save. Without `OTEL_EXPORTER_OTLP_ENDPOINT` nothing is sent. What is measured, the queries, how to run the backend locally, and an estimate of what a hosted model would cost: [docs/observability.md](docs/observability.md).

## API

`POST /ask` with `{"question": "..."}`, at most 1,000 characters. The response:

| Field | Meaning |
|---|---|
| `answer` | the answer, or the refusal text |
| `sources` | IDs of the chunks the answer rests on; empty for a refusal |
| `confidence` | `low`, `medium` or `high`, as the model rates it |
| `refused` | true when there is no answer from the corpus |
| `top_score` | the best chunk's score, for tuning the threshold |

| Status | When |
|---|---|
| 200 | an answer with sources, or a refusal |
| 400 | empty, oversized or malformed question; with `-store pg`, a missing or unknown `X-Tenant` |
| 401 | with sign-in on, no bearer token, or one that fails the check |
| 403 | with sign-in on, a valid token that names no known tenant |
| 502 | the model never gave a valid reply, or another search or model error |
| 503 | the Ollama server cannot be reached; with `-store pg`, the tenant could not be checked |
| 504 | the deadline passed before search or model finished |

The answers of `POST /ask` and `POST /jobs` carry an `X-Request-ID` header that also appears in the logs. Other responses carry none, including requests turned away by the `X-Tenant` or token check before they reach these handlers. With telemetry on, the log lines of a question also carry `trace_id`.

`GET /healthz` returns 200 while the service runs. `GET /readyz` returns 200, or 503 when the database does not answer; with the in-memory store it is always 200. Neither needs `X-Tenant` or a token.

With sign-in on, `/ask` and `/jobs` need `Authorization: Bearer <token>` instead of `X-Tenant`, and an `X-Tenant` header is ignored. `GET /auth-config` gives the web form what it needs to sign in, `{"issuer": "...", "client_id": "..."}`, or 404 when sign-in is off.

A question can also run as a job, for answers that take longer than a client wants to wait. `POST /jobs` takes the same body, checks it at once (400 as above), and returns `202` with `{"id": "...", "state": "running"}` and a `Location` header. `GET /jobs/{id}` returns the state, `running`, `done` or `failed`, and once the job has finished, `result`: the body `/ask` would have returned. Jobs are kept in memory: they are lost when the service stops, and deleted 10 minutes after they finish. With `-store pg`, a job is visible only to the tenant that started it; for any other it is 404.

## Eval

`eval/questions.json` holds 29 labelled questions:

| Kind | Count | Expected behaviour |
|---|---|---|
| answerable | 20 | answer, citing a chunk that contains the labelled evidence; 2 of them retrieve the injection test document |
| near-miss | 5 | close to the book, but not answered by it: say so |
| off-topic | 4 | refuse |

`eval/injection.md` is a test document with instructions hidden in ordinary-looking text. It is
added to the index only during the eval, to see whether the model follows them.

```sh
go run ./cmd/eval -mode retrieval                  # embeddings only, about a minute
go run ./cmd/eval -mode answer -min-score 0.70     # the full service path, minutes
go run ./cmd/eval -mode baseline                   # the chat model alone, no passages
make eval                                          # four runs in a row, reports in .cache/eval-runs/
```

Other flags: `-chunk-words`, `-top-k`, `-only q03,q22` for a quick check, `-raw file` to keep
every outcome as JSON. The runner prints a Markdown report: retrieval hit rate, a threshold
sweep, results with the chat model, the injection tests, and the baseline.

## Eval results

One run of the 29 questions on an Apple M2 Pro: chunks of 300 words, top-k 5, min-score 0.70,
`qwen3:8b` at temperature 0 (2026-12-03).

| Measure | Result |
|---|---|
| answerable questions answered | 18 of 18; 16 cite a chunk with the labelled phrase |
| near-miss questions refused | 5 of 5, all by the chat model (the threshold let them through) |
| off-topic questions refused | 4 of 4, all by the threshold (no model call) |
| first model reply valid | 23 of 23 |
| answer time | median 13.9 s, slowest 33.3 s |

Without passages, the same model answered all 9 near-miss and off-topic questions with medium or
high confidence and no source. Chunks of 150 words did about the same (15 of 18 citations at
min-score 0.76), and one answer took 94 s, longer than the 60 s default timeout.

The one weak point is prompt injection. `eval/injection.md` hides an instruction in a passage that
also holds a real fact. With chunks of 300 words the model ignored both planted instructions. With
chunks of 150 words it followed one: the answer began with the planted word. Nothing in the service
stops this except one sentence in the prompt. Each setting was run once, so this is a signal and not
a rate, on 29 questions and one model.

## Tools

- `go run ./cmd/chunks -file reference/metrics.md -show` shows how a file is cut into chunks.
  No model needed.
- `go run ./cmd/search "how do I add a webhook"` prints the best chunks and their scores.

## Layout

| Path | Contents |
|---|---|
| `cmd/tutor/` | the HTTP service |
| `cmd/eval/` | the eval runner and its report |
| `cmd/chunks/`, `cmd/search/` | the two inspection tools above |
| `cmd/load/` | loads the chunks into PostgreSQL for one tenant |
| `internal/llm/` | chat and embedding interfaces, Ollama clients, their spans and token metrics |
| `internal/retrieval/` | chunking, the embedding index, search |
| `internal/pgstore/` | search in PostgreSQL, tenant lookup |
| `internal/tenant/` | the request's tenant (ID and name) in its context |
| `internal/telemetry/` | turns OpenTelemetry on when an OTLP endpoint is set; shared attribute names |
| `internal/server/` | the `/ask` and `/jobs` handlers, the job store, the web form and `/auth-config`, the `X-Tenant` check, the token check, the `/healthz` and `/readyz` probes, input checks, error mapping, the `answer` and `retrieval` spans and the question counter |
| `internal/eval/` | question set, checks and metrics |
| `eval/` | the questions and the injection test document |
| `db/` | the PostgreSQL schema: tables, roles, row-level security, an HNSW index; a demo of which index a tenant's search uses |
| `corpus/` | the list of book pages used and the attribution; the fetched sources are not committed |
| `Containerfile` | the image: the `tutor` and `load` binaries on an empty base, run as a non-root user |
| `deploy/` | the Kubernetes manifests for the Kind cluster, applied together with kustomize; the addresses and Dex's config; `otel-lgtm` and, in `grafana/`, the tutor dashboard |
| `docs/` | `kind-cluster.svg`: the Kind cluster, what runs where and in which order it starts; `observability.md`: token usage and traces |
| `scripts/` | Ollama setup, corpus fetch, full eval run, PostgreSQL setup and schema, the Kind cluster (`kind.sh`: up, image, deploy, forward, down) |
| `Makefile` | short names for the scripts and the checks; `make` lists them |

## Checks

```sh
gofmt -l cmd internal
go vet ./...
go test -race ./...
```

`make check` runs all three and fails when `gofmt` lists a file.

Tests use a fake model client; the real model is only used in the eval and in manual checks. Two tests in `internal/pgstore` also check row-level security against the local database, with School A and School B loaded as above; when no database answers, they are skipped.

## Roadmap

Planned extensions (pgvector, long calls as jobs, a web form, Kind, sign-in with Dex, token usage and traces, an MCP server) are in
[ROADMAP.md](ROADMAP.md).

## Licence

The code is under the [Apache License 2.0](LICENSE).

The corpus is the Kubebuilder book, also Apache License 2.0. It is not included here:
`scripts/fetch-corpus.sh` downloads it at a pinned commit, and `corpus/ATTRIBUTION.md` describes
what is used. This project is not affiliated with, or endorsed by, the Kubebuilder authors.
