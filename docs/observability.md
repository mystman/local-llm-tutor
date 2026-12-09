# Token usage and traces

The tutor reports what each question costs, in tokens and in time, with OpenTelemetry: a trace per question, and counters per tenant. In the Kind cluster they go to `otel-lgtm`, a one-container backend with Grafana, and a dashboard shows them. Without an OTLP endpoint the tutor sends nothing, and the eval, the tests and a plain `make run` work as before.

```mermaid
flowchart LR
  tutor["tutor"] -- "OTLP over HTTP, port 4318<br/>traces, and metrics every 10 s" --> col["OpenTelemetry Collector"]
  subgraph lgtm["otel-lgtm pod"]
    col --> tempo["Tempo (traces)"]
    col --> prom["Prometheus (metrics)"]
    tempo --> graf["Grafana"]
    prom --> graf
  end
  graf -- "make kind-forward, port 3000" --> browser["browser"]
```

## Turning it on

In Kind it is on: `deploy/config.env` sets `OTEL_EXPORTER_OTLP_ENDPOINT` to the `otel-lgtm` Service, `make kind-deploy` starts the backend, and `make kind-forward` adds Grafana on http://localhost:3000/ next to the tutor and Dex. Open the dashboard "Tutor: tokens and questions". Grafana lets anyone in as admin, the image's default; only the port-forward on this machine reaches it.

Locally, start the backend with Podman, with the dashboard mounted, and run the tutor with the endpoint set:

```
podman run -d --rm --name otel-lgtm -p 127.0.0.1:3000:3000 -p 127.0.0.1:4318:4318 \
  -v "$PWD/deploy/grafana/provider.yaml:/otel-lgtm/grafana/conf/provisioning/dashboards/tutor.yaml:ro" \
  -v "$PWD/deploy/grafana/tutor-dashboard.json:/otel-lgtm/tutor-dashboards/tutor.json:ro" \
  docker.io/grafana/otel-lgtm:0.42.0
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 OTEL_METRIC_EXPORT_INTERVAL=10000 make run
podman stop otel-lgtm
```

The first run pulls the image, about 890 MB for arm64. The data lives in the container and is gone when it stops.

The exporters read the standard `OTEL_*` variables. The service name is `tutor` unless `OTEL_SERVICE_NAME` says otherwise. Metrics go out every 60 s by default; `OTEL_METRIC_EXPORT_INTERVAL` (milliseconds) shortens that, and the Kind deploy sets 10 s.

## The names

The GenAI names come from the OpenTelemetry semantic conventions for generative AI, v0.1.0 (`open-telemetry/semantic-conventions-genai`), whose status is Development: they can still change. No Go package carried them when this was built (2026-12-09), so they are constants in `internal/llm/telemetry.go`, `internal/server/telemetry.go` and `internal/telemetry`. The `tutor.*` names are ours; there is no convention yet for refusals.

## Spans

One question is one trace:

```
answer                                   tutor.tenant, tutor.outcome, tutor.refused, tutor.top_score, tutor.attempts
├── retrieval                            gen_ai.retrieval.top_k, tutor.retrieval.hits
│   └── embeddings embeddinggemma-2:270m gen_ai.usage.input_tokens
└── chat qwen3:8b                        gen_ai.usage.input_tokens, .output_tokens, .cache_read.input_tokens
    (a second chat span when the first reply was invalid and was retried)
```

The `chat` and `embeddings` spans are kind CLIENT and also carry `gen_ai.operation.name`, `gen_ai.provider.name` (`ollama`), `gen_ai.request.model`, `gen_ai.response.model`, `server.address` and `server.port`. A failed call has `error.type`: `timeout`, `canceled`, `unavailable` or `_OTHER`. A question refused at the threshold has no `chat` span: it never reaches the model.

`tutor.outcome` is one of `answered`, `refused_threshold` (the best passage scored below `-min-score`), `refused_model` (the model cited no passage), `error` (a status of 500 or more) and `canceled` (the caller left). The token counts are on the model spans only, not on `answer`: the conventions warn that tokens reported on several spans get counted twice when summed.

The log lines of a question carry `trace_id` next to `request_id`, and the "model replied" line the token counts, so a log line leads to its trace in Grafana (Explore, Tempo, search by trace ID).

Prompts, answers and passages are not in the spans. The conventions make them opt-in, and the passages are the book's text.

## Metrics

Prometheus turns the dots into underscores and adds the unit and `_total` suffixes. All carry `tutor_tenant` when the request had a tenant (with `-store pg`), and `service_name="tutor"`.

| OpenTelemetry name | Prometheus name | Type | Other labels |
|---|---|---|---|
| `gen_ai.client.inference.usage.input_tokens` | `gen_ai_client_inference_usage_input_tokens_total` | counter | `gen_ai_token_modality`, model and server labels |
| `gen_ai.client.inference.usage.output_tokens` | `gen_ai_client_inference_usage_output_tokens_total` | counter | as above |
| `gen_ai.client.inference.usage.cache_read.input_tokens` | `gen_ai_client_inference_usage_cache_read_input_tokens_total` | counter | as above |
| `gen_ai.client.inference.duration` | `gen_ai_client_inference_duration_seconds` | histogram | model and server labels, `error_type` |
| `gen_ai.client.embeddings.duration` | `gen_ai_client_embeddings_duration_seconds` | histogram | as above |
| `gen_ai.client.embeddings.operation.input_tokens` | `gen_ai_client_embeddings_operation_input_tokens` | histogram | as above |
| `gen_ai.retrieval.duration` | `gen_ai_retrieval_duration_seconds` | histogram | `error_type` |
| `tutor.questions` | `tutor_questions_total` | counter | `tutor_outcome` |

Output tokens include the model's thinking. Ollama's `eval_count` counts them (measured: a reply of three characters, `391`, after 1,944 characters of thinking had an `eval_count` of 755), and the conventions ask for them in `output_tokens`. Ollama gives no separate count, so `gen_ai.usage.reasoning.output_tokens` is not set.

Totals come from these counters, not from summing span attributes: metrics are not sampled, and each token is counted once.

## The dashboard

`deploy/grafana/tutor-dashboard.json`, loaded by Grafana through `deploy/grafana/provider.yaml`. In Kind both are in the ConfigMap `otel-lgtm-dashboards`, which kustomize generates, so a change to the dashboard starts a new `otel-lgtm` pod.

| Panel | Query | What it shows |
|---|---|---|
| Output tokens by tenant | `sum by (tutor_tenant) (gen_ai_client_inference_usage_output_tokens_total)` | who used how many output tokens (showback) |
| Input tokens by tenant | `sum by (tutor_tenant) (gen_ai_client_inference_usage_input_tokens_total)` | the same for prompt tokens: the question, the passages and the instructions |
| Questions by outcome | `sum by (tutor_outcome) (tutor_questions_total)` | answered, refused at the threshold, refused by the model, failed |
| Output tokens by tenant over time | the first query, as a time series | each step is one chat call |
| Questions by outcome over time | the third query, as a time series | when the questions came |
| Chat call duration | `histogram_quantile(0.5, sum by (le) (gen_ai_client_inference_duration_seconds_bucket))`, and `0.95` | median and 95th percentile of one chat call; with few calls the values are bucket bounds, not exact times |
| Output tokens per chat call, by tenant | `sum by (tutor_tenant) (gen_ai_client_inference_usage_output_tokens_total) / sum by (tutor_tenant) (gen_ai_client_inference_duration_seconds_count)` | the average reply length; thinking makes most of it |
| Tokens the threshold saved (estimate) | `sum(tutor_questions_total{tutor_outcome="refused_threshold"}) * (sum(...input_tokens_total) + sum(...output_tokens_total)) / sum(gen_ai_client_inference_duration_seconds_count)` | threshold refusals times the average tokens of one chat call; an estimate, because those questions never reached the model |
| Retrieval duration | `histogram_quantile(0.5, sum by (le) (gen_ai_retrieval_duration_seconds_bucket))` | the median search, embedding the question included |

### Why the totals count from the tutor's start

The panels show the counters' current values, not `increase()` over the time range. A counter series appears in Prometheus with its first value already in it: after the first question of a tenant the first sample is, say, 334, with no 0 before it. `increase()` and `rate()` compare samples within the series, so they miss that first step, and with a few questions they showed 0 for every tenant (seen 2026-12-09). Prometheus v3.16 can inject a 0 at the start time (`created-timestamp-zero-ingestion`, or `st-synthesis`), but both are feature flags, and its documentation lists only scrape formats as sources of start times, not OTLP.

So the dashboard counts from the start of the tutor pod: a new pod starts again from zero. A new `otel-lgtm` pod loses nothing of this, because the tutor keeps the running totals and sends them again on its next export. Traces are lost with the backend's data.

## What a hosted model would cost (an estimate)

Measured in Kind on 2026-12-09: two answered questions used 1,186 and 831 input tokens, and 334 and 477 output tokens, about 1,010 in and 405 out on average. Claude Haiku 5.5 is priced at $0.10 per million input tokens and $0.50 per million output tokens for prompts up to 100,000 tokens ([model overview](https://platform.claude.com/docs/en/models/haiku-5-5/overview), read 2026-12-09):

```
1,010 × $0.10 / 1,000,000 + 405 × $0.50 / 1,000,000 ≈ $0.0003 per answered question, about $0.30 per 1,000
```

A rough estimate, not a quote: another model has another tokenizer (the same text gives another count), it thinks for a different length, and two questions are a tiny sample. It shows the order of magnitude, and that output tokens, mostly thinking here, cost more than the longer prompt. A question refused at the threshold costs only its embedding.

## Not covered

The load Jobs' embedding tokens (`cmd/load` does not call `telemetry.Setup`), logs in Loki (the tutor logs to stdout), Ollama's own traces, sampling, alerts, and keeping the backend's data across pods.
