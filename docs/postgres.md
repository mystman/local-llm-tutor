# PostgreSQL store (optional)

The chunks can also live in PostgreSQL with pgvector, shared by two made-up tenants, School A and School B. Row-level security keeps them apart: the search query has no tenant condition of its own, and the database still returns only the asking tenant's chunks. A request names its tenant in an `X-Tenant` header, a stand-in for sign-in; in the [Kind cluster](kind.md), the tenant comes from a sign-in instead.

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
