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
| `internal/llm/` | the chat and embedding interfaces and their Ollama clients; each call is a span with its token counts, and adds to the GenAI token and duration metrics (`telemetry.go` holds the names) |
| `internal/server/` | HTTP handlers (`/ask`, `/jobs`), the in-memory job store, the web form (`form.html`, embedded and served at `GET /` outside the tenant check by `WithPage`, which also serves `GET /auth-config`; with sign-in on, the form signs in at Dex with code + PKCE in its own script), the token check (`RequireToken` in `token.go`, used instead of `RequireTenant` when sign-in is on), the probes (`/healthz`, `/readyz` with a database ping, also outside the tenant check, by `WithProbes`), input checks, error mapping; `telemetry.go`: the `answer` and `retrieval` spans and the `tutor.questions` counter |
| `internal/eval/` | reads the question set, checks chunks and answers against it, and counts the results (hit rate, threshold sweep, summary) |
| `eval/` | `questions.json`: 29 labelled questions (18 answerable, 2 injection tests, 5 near-miss, 4 off-topic); `injection.md`: a test document with injected instructions, indexed only by the eval |
| `internal/retrieval/` | chunking, the embedding index (build, save, load) and search |
| `cmd/chunks/` | shows how the corpus is cut into chunks, no model needed |
| `cmd/search/` | prints the best chunks and scores for a question; builds the index on first run |
| `cmd/load/` | loads the chunks and vectors of the index file into PostgreSQL for one tenant (`-tenant`, `-prefix`), replacing that tenant's chunks |
| `internal/pgstore/` | the PostgreSQL store: search (implements `server.Searcher`), tenant lookup, vectors as pgvector text |
| `internal/tenant/` | carries the request's tenant ID and name in its context |
| `internal/telemetry/` | `Setup` installs the OTLP trace and metric exporters when `OTEL_EXPORTER_OTLP_ENDPOINT` is set, and nothing otherwise; shared attribute names, `tutor.tenant` from the context |
| `db/` | the schema, applied in name order: `001_init.sql` (extension, tables), `002_roles.sql` (`tutor_owner`, `tutor_app`), `003_rls.sql` (row-level security on `chunks`), `004_hnsw.sql` (an HNSW index on the vectors, practice only); `demo_hnsw_filter.sql` shows which index a School B search uses and is not applied by the script |
| `.cache/` | the saved embedding index, the eval reports (`eval-runs/`), and `kind/kustomization.yaml`, the overlay `kind.sh` writes with the image tag; ignored by git |
| `corpus/` | the list of corpus files, the attribution, and the fetched book sources (ignored by git) |
| `scripts/` | `setup-ollama.sh`, `fetch-corpus.sh`, `run-eval.sh` (the four eval runs one after the other, reports in `.cache/eval-runs/`), `setup-postgres.sh` (the Podman container; passwords in `.env`), `apply-schema.sh` (builds the `tutor` database from `db/`; `--reset` rebuilds), `kind.sh` (the Kind cluster: `up`, `image`, `deploy`, `forward`, `down`) |
| `Makefile` | short names for the scripts and the checks; each target runs one script or one Go command; `make` lists them |
| `Containerfile` | the image: `tutor` and `load`, static, on `scratch`, user 65532 |
| `deploy/` | Kubernetes manifests for Kind, applied together: `kustomization.yaml` (the list, and three ConfigMaps generated with a content hash in the name), `config.env` (Ollama, database, sign-in and telemetry addresses), namespace, PostgreSQL StatefulSet, the `ollama` ExternalName Service, the two load Jobs, `dex-config.yaml` (Dex's config as a template, the two users), `dex.yaml` (Deployment, Service), the tutor Deployment and Service, `otel-lgtm.yaml` (the telemetry backend with Grafana), `grafana/` (the tutor dashboard and its provider file) |
| `docs/` | the details the README links to: `architecture.md` (the parts, a question's path, trust boundaries, decisions, the layout) with `components.svg`; `kind.md` with `kind-cluster.svg` (what runs where, and the start order); `postgres.md`; `api.md`; `eval.md` (the eval and its results); `observability.md` (the spans, the metrics, the dashboard's queries, a local backend, a hosted-model cost estimate); `development.md` (flags, tools, checks). The README is the short entry page: intro, quick start, the docs table, the headline eval result |
| `.env` | database passwords written by `setup-postgres.sh`, ignored by git; the Kind cluster does not use it |
| `.tmp/` | local scratch notes, ignored by git |

## Run

`make` lists the targets; each runs one script or one Go command, and those also work on their own.

```
make ollama                         # setup-ollama.sh: installs Ollama (Homebrew), pulls the two models; the server runs in its own terminal (the script prints the command)
make corpus                         # fetch-corpus.sh: fetches the Kubebuilder book sources into corpus/kubebuilder
make run                            # go run ./cmd/tutor; flags: -timeout (60s), -top-k (5), -min-score (0.70), -think (default, on, off)
curl -s -X POST localhost:8080/ask -d '{"question":"What is a controller?"}'
# or open http://127.0.0.1:8080/ in a browser: the web form asks through /jobs
```

The eval needs the same two models and the corpus. `-mode retrieval` embeds only and takes about a
minute; `-mode answer` also calls the chat model and takes minutes; `-mode baseline` asks the chat
model with no passages. Flags: `-chunk-words`, `-top-k`, `-min-score`, `-think`, `-only q03,q22`, `-raw file`.

```
go run ./cmd/eval -mode retrieval -chunk-words 300
go run ./cmd/eval -mode answer -min-score 0.70
```

The PostgreSQL store (optional) needs Podman:

```
make pg                             # setup-postgres.sh: PostgreSQL 19 with pgvector 0.8.7 on 127.0.0.1:5432
make schema                         # apply-schema.sh; run it with --reset to delete the database and its roles first
(set -a; . ./.env; go run ./cmd/load -tenant "School A")
(set -a; . ./.env; go run ./cmd/load -tenant "School B" -prefix plugins/extending/)
(set -a; . ./.env; go run ./cmd/tutor -store pg)   # -db sets the address; requests need an X-Tenant header
```

The schema files run once each and are not tracked: after a new file in `db/`, rebuild with `apply-schema.sh --reset` and load the chunks again. `CREATE EXTENSION vector` needs a superuser, so `apply-schema.sh` runs the files as `postgres`.

The Kind cluster (optional) needs Podman, kind, kubectl and htpasswd; Ollama stays on the host. `scripts/kind.sh` does the work, one subcommand per make target. The first deploy makes the database passwords at random and keeps them only in the Secret `tutor-db`, and the sign-in users' passwords with their bcrypt hashes in the Secret `tutor-dex`; later deploys leave both alone, because the database was created with its passwords:

```
make kind-up                        # cluster "tutor" when missing
make kind-image                     # builds the image, tags it dev-<start of the image ID>, loads it into the node
make kind-deploy                    # kind-up, kind-image, Secrets and two ConfigMaps, deletes the old Jobs, one kubectl apply -k, waits; safe to run again
make kind-forward                   # port-forwards to the tutor (8081), Dex (5556) and Grafana (3000); a port-forward whose pod was replaced is started again, and requests fail for about 3 s meanwhile; Ctrl-C stops all three
make kind-down                      # deletes the cluster, its data and the passwords
```

Deploy in one apply: `kind.sh deploy` writes `.cache/kind/kustomization.yaml` (`resources: ../../deploy` and the image tag) and applies it with `kubectl apply -k`, so everything starts at once; the waits at the end only report. Order comes from the init containers. `deploy/kustomization.yaml` must keep `namespace: tutor`: without it the generated ConfigMaps have no namespace, and kustomize leaves the pods' references to them unrenamed, with no error. `tutor-config` (from `config.env`), `dex-config` (from `dex-config.yaml`) and `otel-lgtm-dashboards` (from `grafana/`) get a content hash in their names, so a change restarts the pods that read them; nothing else restarts pods, and an unchanged image keeps its tag. `postgres-init` (`db/0*.sql`) and `corpus` are made by the script, because kustomize refuses files outside `deploy/`; their pods need no restart. The old Jobs are deleted before the apply, because a Job's pod template cannot change and a new tag changes it.

Sign-in in Kind: the tutor runs with `-oidc-issuer`, `-oidc-jwks` and `-oidc-client` (all three together, only with `-store pg`; values in `deploy/config.env`). The issuer is `http://localhost:5556/dex`, the address the browser reaches Dex on through the port-forward, and the `iss` of every token; the tutor fetches the keys inside the cluster (`OIDC_JWKS`) with go-oidc's `NewRemoteKeySet` and `NewVerifier`, with no discovery. Dex does not expand variables in `issuer`: the image's entrypoint renders the config with gomplate (`{{ getenv ... }}`) into `/tmp`, so the pod has an `emptyDir` there; client ID and password hashes come through Dex's own `idEnv` and `hashFromEnv`. Dex's access tokens carry the same claims as its ID tokens, `aud` is the form's client `tutor-web`, and the tenant is the token's one group. Storage is in memory: a Dex restart makes new keys, and earlier tokens get 401. The form must be opened at `http://localhost:8081/`, the only redirect URI and allowed origin.

Telemetry: the tutor sends traces and metrics over OTLP/HTTP only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set (`telemetry.Setup` in `cmd/tutor`; the eval, the loader and the tests never send). In Kind, `deploy/config.env` points it at `otel-lgtm` (`grafana/otel-lgtm:0.42.0`, port 4318, Grafana on 3000, data in an `emptyDir`, run as UID 10001 with group 0, which the image supports; Tempo 3.1.1 also needs `/var/tempo` writable, so it has its own `emptyDir`). The GenAI names follow the semantic conventions v0.1.0 (Development); no Go package carries them, so they are constants. Ollama's `eval_count` includes the thinking tokens, and `gen_ai.usage.output_tokens` takes it as is. The dashboard shows counter values since the tutor started, not `increase()`: a new series arrives with its first value already in it, and `increase()` missed it. Details and queries: `docs/observability.md`.

No registry: the script builds with Podman and copies the image in with `kind load image-archive`; the tag is not `:latest`, so the kubelet does not try to pull it. Pods reach Ollama through the ExternalName Service `ollama` (to `host.containers.internal`, which Podman's gvproxy forwards to the host's 127.0.0.1). `OLLAMA_HOST` must be the full name `ollama.tutor.svc.cluster.local`: Ollama on 127.0.0.1 checks the Host header and answers 403 to a bare `ollama` (`allowedHost` in its `server/routes.go`; names ending in `.local` pass). The Jobs and the tutor wait for PostgreSQL in an initContainer with `pg_isready`; the image runs the schema files on a socket-only server, so TCP answers only after them.

The service listens on `127.0.0.1:8080` (`-addr` changes it; the pod uses `:8080`) and talks to Ollama at `OLLAMA_HOST`, or the default local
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

`POST /jobs` runs the same steps (`Server.answer`) in a goroutine and returns 202 with a job ID at once; `GET /jobs/{id}` returns `running`, `done` or `failed`, and the `/ask` body as `result`. The job's context is `context.WithoutCancel` of the request, so it keeps the tenant but not the request's end, with the same `-timeout`. Jobs live in a map in memory, are lost on restart, are deleted 10 minutes after they finish, and are visible only to the tenant that started them (404 otherwise).

With `-store pg` the same steps run, but the search is one SQL query. `server.RequireTenant` reads `X-Tenant`, looks the name up in `tenants` (400 when missing or unknown) and puts the tenant ID in the request context. With sign-in on, `server.RequireToken` does this instead: it checks the bearer token (401 when missing or failing), takes the tenant name from the `groups` claim, which must hold exactly one entry, and looks it up the same way (403 when there is none or it is unknown); `X-Tenant` is then ignored. `pgstore.Searcher` opens a transaction, sets the tenant with `set_config('app.tenant_id', $1, true)`, and orders by `embedding <#> $1`; the query has no tenant condition, because row-level security adds it. A context without a tenant is an error (`pgstore.ErrNoTenant`), not an empty result. The service connects as `tutor_app` (read only, not the owner, no `BYPASSRLS`); the loader as `tutor_owner`, and it also sets the tenant, because the policy is forced. Scores match the in-memory index up to rounding: pgvector sums in single precision, Go in double.

## Checks

```
gofmt -l cmd internal
go vet ./...
go test -race ./...
```

`make check` runs all three. All three must be clean before a change is called done. Run `gofmt` on `cmd` and `internal` only:
the fetched corpus contains upstream Go files that are not ours.

## Conventions

- Standard library first. The model client is `github.com/ollama/ollama/api`, the database driver `github.com/jackc/pgx/v5`. No LLM frameworks.
- Tests use a fake `llm.Client`. The real model is only used in manual checks. `internal/pgstore/db_test.go` reads the local database as `tutor_app` (password from the environment or `.env`) and checks row-level security; it needs School A and School B loaded, and is skipped when no database answers.
- Version facts, defaults and limits come from primary documentation. Measured numbers come from
  real runs, never from estimates.
- A JSON schema fixes the shape of a model reply, not its truth. Replies are validated in code.
- Corpus texts are only open-licence texts, are fetched by script rather than copied into the
  repository, are not edited, and are described in `corpus/ATTRIBUTION.md`.
- No secrets in files. Passwords live only in the git-ignored `.env` (local) or the Secrets `tutor-db` and `tutor-dex` (Kind) and reach programs as environment variables. The users in `deploy/dex.yaml` are made up; their passwords and hashes are never written into the repository. Plain English in code, comments and docs.
- Try changes to the Kind scripts or manifests on a throwaway cluster, so the user's cluster and `~/.kube/config` stay untouched: `TUTOR_KIND_CLUSTER=tutor-test KUBECONFIG=<a scratch file> make kind-deploy`, then `make kind-down` with the same two variables.
