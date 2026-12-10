# Development

## Flags of `cmd/tutor`

`-addr` (default 127.0.0.1:8080, reachable only from this machine), `-timeout` (default 60s, covers search, model call and retry together), `-top-k` (5), `-min-score` (0.70), `-index`, `-src`, `-manifest`. The 0.70 threshold is the value the [eval](eval.md) supports. `-store pg` and `-db` select the [PostgreSQL store](postgres.md).

`-think` sets whether the chat model thinks before it answers: `default` leaves it to the model (`qwen3:8b` thinks), `on` or `off` set it in every request. Ollama counts the thinking tokens in the output tokens, so `off` changes the token counts as well as the answers. The eval takes the same flag and prints it in its report.

`-oidc-issuer`, `-oidc-jwks` and `-oidc-client` turn sign-in on, all three together and only with `-store pg`; the [Kind cluster](kind.md) sets them.

## Tools

- `go run ./cmd/chunks -file reference/metrics.md -show` shows how a file is cut into chunks. No model needed.
- `go run ./cmd/search "how do I add a webhook"` prints the best chunks and their scores.

## Checks

```sh
gofmt -l cmd internal
go vet ./...
go test -race ./...
```

`make check` runs all three and fails when `gofmt` lists a file.

Tests use a fake model client; the real model is only used in the eval and in manual checks. Two tests in `internal/pgstore` also check row-level security against the local database, with School A and School B loaded as in [postgres.md](postgres.md); when no database answers, they are skipped.
