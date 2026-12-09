# API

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
