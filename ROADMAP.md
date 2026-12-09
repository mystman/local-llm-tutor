# Roadmap

Planned extensions, in the order they are meant to be done.

## 1. pgvector instead of the in-memory index

Done (2026-12-07): kept alongside the in-memory index and chosen with `-store pg`; see `docs/postgres.md`.

Store the chunks and their embeddings in PostgreSQL with the pgvector extension, and search with a SQL query instead of comparing the question with every chunk in Go.

Two made-up tenants share the table and are kept apart by PostgreSQL row-level security: the search query has no tenant filter of its own, and the database still returns only the asking tenant's chunks.

- Shows: the scores match the in-memory index up to rounding (pgvector sums in single precision), so the eval was not repeated on this store. Speed was not measured; at a few hundred chunks no gain is expected.
- Shows also: why the service connects with a role that neither owns the table nor bypasses row-level security, why the tenant is set per transaction when connections are pooled, and what happens to filtering once an approximate (HNSW) index is added. With the HNSW index in place, the planner still picks the tenant's rows through the primary key and compares them exactly, so no rows are lost; the search turns on `hnsw.iterative_scan` for the case where it would use the index.
- Needs: a PostgreSQL server with pgvector (Homebrew or a container). The `-min-score` threshold can stay as it is: the embeddings have length 1, so pgvector's inner product operator gives the same score, only with its sign flipped.
- Check before starting: how the row-level security policy behaves when no tenant is set, and how the tenant is passed to the database as a query parameter.

## 2. Long calls as jobs

Done (2026-12-07): `POST /jobs` and `GET /jobs/{id}` next to `/ask`, which stays as it is because the eval reads its answer directly; see `docs/api.md`.

`POST /jobs` returns a job ID at once, and the answer is fetched later with `GET /jobs/{id}`.

- Shows: how to handle calls that take longer than a request should. In the eval, the median answer took 14 to 20 seconds depending on the run, and the slowest took 94 seconds, longer than the 60 second default timeout.
- Needs: nothing outside Go. Job state lives in memory and is lost when the service restarts; a finished job is kept for 10 minutes; with `-store pg` a job is visible only to the tenant that started it.

## 3. A simple web form

Done (2026-12-07): `internal/server/form.html` at `GET /`, served outside the tenant check because a browser sends no `X-Tenant` when it loads a page; with `-store pg` the page's Tenant field sets the header; see the README.

One HTML page served by the service, so a question can be tried from a browser without `curl`. It uses the job endpoints from item 2 and shows how long the answer has been on its way.

- Shows: the service used the way a person would use it, with the waiting time visible.
- Needs: no framework, one static page with a few lines of script.

## 4. Kind cluster

Done (2026-12-08): `scripts/kind.sh` (`make kind-deploy` and the other `kind-` targets), the manifests in `deploy/`, the image from `Containerfile`; see `docs/kind.md`.

Everything except Ollama runs in a local Kind cluster on Podman: PostgreSQL, two Jobs that load the tenants' chunks, and the service with `-store pg`. Ollama stays on the host.

- Shows: packaging the service (image, Deployment, Service, probes), PostgreSQL as a StatefulSet with its schema run on the first start, start-up order without a dependsOn (initContainers and readiness), and how a pod reaches a model server outside the cluster.
- The answer to the open question: a pod reaches Ollama through `host.containers.internal`, which Podman's gvproxy forwards to the host's 127.0.0.1, behind an ExternalName Service. The full Service name is needed, because Ollama on 127.0.0.1 answers 403 to a Host header such as `ollama`.
- Needs: Podman, kind and kubectl. No registry: the image is built locally and copied into the cluster.

## 5. Sign-in with Dex

Done (2026-12-08): `deploy/dex.yaml`, the token check in `internal/server/token.go`, the three `-oidc-*` flags, and a Sign in button on the web form; see `docs/kind.md`.

In the Kind cluster, `/ask` and `/jobs` answer only requests with a token from Dex, and the tenant comes from the token instead of the `X-Tenant` header. The web form signs in with the authorization code flow and PKCE. Without the flags, the service works as before.

- Shows: token checks in front of an API (signature, issuer, audience, expiry), and what the service needs to know about the user: here only the tenant, from the token's one group.
- Shows also: why a browser page signs in with PKCE (it cannot keep a client secret), why the identity provider must allow the page's origin (CORS), and why the issuer is the address the browser uses while the service fetches the signing keys inside the cluster.
- Needs: Dex in the cluster from item 4, and `github.com/coreos/go-oidc/v3` for the token check. The users are made up and listed in Dex's config; their passwords are made on the first deploy and kept in a Secret.

## 6. Token usage and traces

Done (2026-12-10): `internal/telemetry`, the spans and metrics in `internal/llm` and `internal/server`, `deploy/otel-lgtm.yaml` with a provisioned Grafana dashboard (`deploy/grafana/`), and `make kind-forward` adds Grafana on port 3000; see `docs/observability.md`.

Count the tokens each request uses, per tenant, and trace where its time goes: embedding the question, the search, and the chat call. The service reports both with OpenTelemetry, to a backend in the Kind cluster.

- Shows: what a question costs in tokens and time, per tenant (showback: who used how much, without billing), and what the threshold refusals save, since they never call the chat model. A hosted model's price would appear only as a labelled estimate.
- Shows also: the OpenTelemetry semantic conventions for generative AI on a real service: a span per model call with its token counts, and totals taken from metrics, not from summed spans. The conventions are still in Development status (checked 2026-12-08).
- Needs: the token counts Ollama returns (`prompt_eval_count`, `eval_count`); the OpenTelemetry Go SDK; a backend such as the `grafana/otel-lgtm` image, which is made for development and testing.
- The answers to the open questions: `eval_count` includes the thinking tokens (measured), so `gen_ai.usage.output_tokens` takes it as is. No Go package carries the GenAI names of the conventions v0.1.0, so they are constants in the code. The `otel-lgtm` pod used about 620 MB in Kind (measured 2026-12-09).

## 7. An MCP server

A second program, `cmd/mcp`, that offers the tutor's question answering as a tool over the Model Context Protocol (MCP), so an MCP host such as a coding agent or a chat app can ask the book a question and get the answer with its sources.

- Shows: MCP from the server side: how a tool is described (name, description, input schema), what a tool result carries, and how a local host starts the server over stdio. The tool would return the same fields as `/ask`, sources and refusal included.
- Shows also: that the existing checks still apply when the caller is a model. The same question length limit holds, and the passages are still text, not instructions.
- Needs: the MCP Go SDK (`github.com/modelcontextprotocol/go-sdk`). Check before starting: its current version and which specification revision it implements, and which local host to test it with.
- Links to item 5: over HTTP, an MCP server acts as an OAuth resource server, so the Dex sign-in could protect it too.

## Not planned

A hosted model behind the same interface. It would send questions and passages to an outside service, and the project is meant to run entirely on one machine.
