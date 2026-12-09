# Architecture

The tutor is one Go process. It answers a question from passages of the Kubebuilder book, or refuses. Around it sit a model server (Ollama), and optionally a database (PostgreSQL with pgvector), a sign-in service (Dex) and a telemetry backend (otel-lgtm). This page shows how the parts fit together; the other pages in `docs/` give the details of each.

![The tutor's parts: who calls it, its layers, and what it talks to](components.svg)

## Three ways to run it

| | Local, in memory | Local, PostgreSQL | Kind cluster |
|---|---|---|---|
| Start | `make run` | `go run ./cmd/tutor -store pg` | `make kind-deploy` |
| Chunks | `.cache/index.json`, searched in memory | PostgreSQL in Podman | PostgreSQL as a StatefulSet |
| Tenant | none | the `X-Tenant` header | the one group in a Dex token |
| Sign-in | off | off | on |
| Telemetry | when `OTEL_EXPORTER_OTLP_ENDPOINT` is set | the same | on, to `otel-lgtm` |
| Details | [README](../README.md) | [postgres.md](postgres.md) | [kind.md](kind.md) |

Ollama runs on the host in all three. The code is the same: `cmd/tutor` picks the searcher (`-store`) and the tenant check (`-oidc-*` flags) at start.

## A question's path

1. The book is cut into chunks of at most 300 words along its headings. Each chunk has a stable ID such as `reference/metrics.md#metrics-configuration`.
2. Every chunk is embedded once with `embeddinggemma-2:270m`. The index is saved to `.cache/index.json` and rebuilt when the model or the corpus changes; `cmd/load` copies it into PostgreSQL, one tenant at a time.
3. A question is embedded the same way and compared with the chunks. If the best score is below `-min-score`, the service refuses without calling the chat model.
4. Otherwise the best `-top-k` chunks go into the prompt with their IDs. The prompt asks for JSON that matches a schema, and the same schema goes into Ollama's `format` field.
5. The reply is parsed and checked in code. A JSON schema fixes the shape of a reply, not its truth, so the service also checks that every cited ID was in the prompt. One retry, then 502. A reply that cites nothing counts as a refusal.

In the Kind cluster the same steps run behind a sign-in, through a job, with the search in PostgreSQL:

```mermaid
sequenceDiagram
  participant B as Browser
  participant D as Dex
  participant T as tutor
  participant P as PostgreSQL
  participant O as Ollama
  B->>D: sign in (code + PKCE)
  D-->>B: access token, group = tenant
  B->>T: POST /jobs with the token
  T->>T: check signature (Dex's keys), issuer, audience, expiry
  T->>P: tenant name to ID
  T-->>B: 202 and a job ID
  Note over T,O: span "answer" starts
  T->>O: embed the question (span "embeddings", inside "retrieval")
  T->>P: set app.tenant_id, best chunks by inner product
  P-->>T: only this tenant's chunks (row-level security)
  alt best score below -min-score
    T->>T: refusal, no chat call
  else
    T->>O: prompt with chunk IDs and the JSON schema (span "chat", with tokens)
    O-->>T: JSON reply
    T->>T: parse, check the cited IDs, retry once
  end
  B->>T: GET /jobs/{id} until done
  T-->>B: the answer or the refusal
```

The spans and metrics of each step are described in [observability.md](observability.md), the endpoints and status codes in [api.md](api.md).

## Data

- The corpus is the Kubebuilder book, fetched at a pinned commit by `scripts/fetch-corpus.sh`; `corpus/files.txt` lists the pages used. Nothing of the book is committed.
- In PostgreSQL, `tenants` holds the names (School A, School B) and `chunks` holds each tenant's chunks with a `vector(768)`. The key is the tenant and the chunk ID, so two tenants can hold the same chunk. A check refuses vectors whose length is not 1, because the score is the inner product and `-min-score` assumes it equals the cosine.
- School A holds all 361 chunks, School B only the 38 under `plugins/extending/`. The same question can be answered for one tenant and refused for the other.
- Jobs live in the tutor's memory for 10 minutes after they finish. Dex keeps its keys and sessions in memory. otel-lgtm keeps its data in an `emptyDir`. Only PostgreSQL has a volume.

## Trust boundaries

- **Tenant isolation is in the database.** The service connects as `tutor_app`, which can only read, does not own the tables and has no `BYPASSRLS`. The policy is forced, so it binds the owner too. Each search sets the tenant inside its own transaction; the query has no tenant condition, and with no tenant set no rows are visible. Locally `X-Tenant` is a stand-in: anyone can name any tenant.
- **Sign-in in Kind.** The browser page signs in with the code flow and PKCE, because a page cannot keep a client secret. The tutor checks the token itself: signature against Dex's keys, issuer, audience and expiry. The issuer is the address the browser uses (`localhost:5556`), so the tutor fetches the keys from Dex's in-cluster address instead of through discovery.
- **Passwords** live only in the git-ignored `.env` (local) or the Secrets `tutor-db` and `tutor-dex` (Kind). The two users are made up.
- **Model output is not trusted.** The schema fixes the shape, the code checks the citations. Text in the passages is data, not instructions, but only one sentence in the prompt says so: the [eval](eval.md) caught the model following a planted instruction once.
- **Ollama** listens on the host's 127.0.0.1. Pods reach it through Podman's `host.containers.internal`, and must use the full Service name, because Ollama answers 403 to Host headers that do not look local.
- **The image** holds only the two static binaries on `scratch` and runs as user 65532.

## Decisions and their costs

| Decision | Why | Cost |
|---|---|---|
| Standard library and the Ollama client, no LLM framework | every step is visible in the code | retry, schema and prompt are written by hand |
| A score threshold before the chat model | off-topic questions never reach the model and use no chat tokens | near-miss and answerable scores overlap, so the model must refuse those itself |
| Citations checked in code | a reply cannot cite a passage it was not given | a cited passage can still be misread; only the eval measures that |
| Jobs in memory | no queue or store to run | one replica only; jobs are lost on restart |
| Row-level security, forced | a forgotten tenant condition cannot leak another tenant's chunks | every search is a transaction that sets the tenant first |
| No OIDC discovery | the issuer address works only from the browser | two addresses to configure: issuer and keys |
| Dex with storage in memory | nothing to set up | a Dex restart makes new keys, and every user signs in again |
| GenAI names as constants | no Go package carries the semantic conventions v0.1.0 | the conventions are in Development, so names may change |
| Dashboard totals since the tutor started | `increase()` missed a counter's first sample | the totals start from zero after a tutor restart |
| One `kubectl apply`, order from init containers | no ordering tool | on a first deploy the tutor can be ready before the load Jobs, and refuses until they finish |

## Layout

| Path | Contents |
|---|---|
| `cmd/tutor/` | the HTTP service |
| `cmd/eval/` | the eval runner and its report |
| `cmd/chunks/`, `cmd/search/` | two inspection tools, see [development.md](development.md) |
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
| `docs/` | this page and its diagram, the Kind cluster with its diagram, PostgreSQL, the API, the eval, observability, development |
| `scripts/` | Ollama setup, corpus fetch, full eval run, PostgreSQL setup and schema, the Kind cluster (`kind.sh`: up, image, deploy, forward, down) |
| `Makefile` | short names for the scripts and the checks; `make` lists them |
