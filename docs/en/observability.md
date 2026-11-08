# Observability (OTel integration + AI degradation contract)

[中文](../observability.md) | **English**

> Implementation doc for ADR-032 (AI degradation contract and circuit breaker) and ADR-033 (OpenTelemetry integration).
> One-sentence summary: **observability must never hold availability hostage** — OTel down = no traces, AI down = no enrichment;
> the alert pipeline itself stays online forever.

## 1. AI degradation contract (ADR-032)

When L1 (embedded / remote System One decision model) or L2 (openai_compat cloud summarization) fails:

| Iron rule | Behavior |
|---|---|
| **Never blocks** | A single analyzer error / timeout / **panic** costs only its own contribution: the other analyzers participate as usual, and the event still passes through every gate and notifies. A panic is contained at the analyzer level (it no longer punches through the whole enrich gate). |
| **Bounded** | Every analyzer has its own call limit (the default 2s iron rule; a cloud provider may declare up to 30s); N consecutive failures (default 3) trip the **circuit breaker**: once open it fails fast (the endpoint is no longer touched, the per-event budget is not eaten), probes half-open after the cooldown (default 60s), and closes on success. The daily-budget breaker (the tier-2 daily cap) applies independently. |
| **Annotatable** | Every affected event carries the machine annotation `ai_degraded` tag (a `name:reason` list, reason ∈ `timeout` \| `panic` \| `error` \| `breaker_open`) plus a human-readable marker line `[AI增强降级] …` at the end of the notification body; the notification row persists it in `notifications.ai_status`. Events served from the cluster cache carry the current breaker-state annotation too (a cached success does not mask the current failure). |
| **Discoverable** | Four independent discovery paths; see §1.2. |

When a breaker opens, a self-alert event `mibee-bell/ai.analyzer_degraded` is published (error severity, dedup key `ai-degraded-<analyzer>`) — **to actually reach a person it needs a matching rule** (see the §3 runbook).

### 1.1 Failure classification and metrics

The `result` values of `bell_ai_calls_total{analyzer,result}`:

| result | Meaning |
|---|---|
| `ok` | success |
| `timeout` | exceeded that analyzer's call limit |
| `panic` | analyzer panic (contained) |
| `error` | other errors (network / HTTP non-200 / invalid output) |
| `cache_hit` | cluster-cache hit (the model is not called) |
| `budget_skipped` | tier-2 daily budget exhausted, skipped |
| `breaker_skipped` | breaker open, fail fast |

New metrics:

- `bell_ai_breaker_opens_total{analyzer}` — breaker open count (`increase()` = "the AI layer broke once again")
- `bell_ai_breaker_state{analyzer,state}` — current breaker state (closed/open/half_open; the current state = 1)

### 1.2 The four discovery paths

1. **Metrics**: `increase(bell_ai_breaker_opens_total[5m]) > 0`, or `bell_ai_calls_total{result=~"timeout|panic|error"}` growing continuously.
2. **API**: `GET /api/v1/ai/status` → `{degraded, breaker_open, daily_budget, tier2_used_today, analyzers:[{name,tier,state,consecutive_errors,last_reason,last_error,last_error_at,last_ok_at,breaker_opens}]}`.
3. **UI**: the "AI runtime health" card in Settings (live state / consecutive failures / last error); the "AI degraded" badge in the notification center list + ai_status and trace id in the detail view.
4. **Self-alert**: the `ai.analyzer_degraded` event goes through the ordinary pipeline (with a rule configured it lands directly in a notification channel).

## 2. OpenTelemetry integration (ADR-033)

### 2.1 Configuration (the "Observability (OpenTelemetry)" card in the web Settings page, or config.yaml; takes effect after restart)

> The settings page = `PUT /api/v1/settings/telemetry` (ADR-035), with header values masked on the round trip; equivalent to editing the yaml `otel:` section directly.

```yaml
otel:
  enabled: true
  endpoint: "otel-collector:4317"   # host:port; LAN collector
  protocol: grpc                    # grpc (default) | http
  insecure: true                    # plain-text transport on the LAN; use TLS + headers for public endpoints
  headers: {}                       # e.g. collector auth {"authorization":"Bearer ..."}
  sample_ratio: 1.0                 # 0..1, ParentBased ratio sampling
  service_name: mibee-bell          # default mibee-bell
```

Behavior highlights:

- **Off by default**; `enabled: true` with a missing/invalid endpoint → startup validation fails (fail-fast, consistent with the other config).
- **A collector unreachable at runtime is not fatal**: OTLP exports asynchronously in batches and retries in the background; errors in the setup phase merely degrade to "no traces" with a WARN, and the process keeps serving.
- **W3C tracecontext propagation is always on**: even with otel off, the ingest endpoints still pass `traceparent` through (consistent behavior, zero overhead).
- Metrics stay native Prometheus (`/metrics`). There is no official prometheus→OTLP bridge on the Go side; the standard wiring is the collector's **prometheus receiver scraping `/metrics`** (see the §2.4 collector example), where trace and metric converge in the collector.

### 2.2 Span catalog

| Span | Attachment point | Key attributes |
|---|---|---|
| `bell.http` | All HTTP entry points (admin API / every ingest endpoint / traceparent re-injected into the response) | `http.request.method`, `url.path`, `http.response.status_code`, `bell.route` |
| `bell.pipeline` | One per event (starting at the sink) | `bell.event_id`, `bell.source`, `bell.type`, `bell.severity`, `bell.dedup_key`, `bell.rule` |
| `bell.gate` | Once per gate | `bell.gate`, `bell.gate.drop`, `bell.gate.reason` |
| `bell.ai.analyzer` | Once per analyzer | `bell.analyzer`, `bell.tier`, `bell.ai.result` (ok/timeout/panic/error) |
| `bell.channel` | Once per channel delivery (async worker, re-attached to the original trace via the remote span context) | `bell.channel`, `bell.notification_id`, `bell.channel.result` (sent/failed/skipped:*), `bell.channel.attempts` |

Correlations:

- **Notification ↔ trace**: `notifications.trace_id` shares the id with the `bell.pipeline` span; the span attributes carry `bell.event_id` (the ingest HTTP trace and the pipeline trace are cross-searchable via the event_id attribute — the event bus is async and decoupled, so the HTTP span and the pipeline span belong to two different traces).
- **Logs ↔ trace**: log lines inside a span context automatically carry `trace_id`/`span_id` (an slog wrapping handler).

### 2.3 New notification-row fields (migration 003)

The `notifications` table gains `ai_status` (degradation annotation; empty = enrichment fully healthy) and `trace_id` (the whole chain can be traced back), output under the same names by the API/JSON (PascalCase: `AIStatus`/`TraceID`).

### 2.4 Minimal collector (example)

```yaml
# otelcol-config.yaml — traces over OTLP, metrics scraped from /metrics; after they converge, any backend you like
receivers:
  otlp:
    protocols:
      grpc: { endpoint: 0.0.0.0:4317 }
      http: { endpoint: 0.0.0.0:4318 }
  prometheus:
    config:
      scrape_configs:
        - job_name: mibee-bell
          scrape_interval: 15s
          static_configs: [{ targets: ["bell-host:9080"] }]
processors:
  batch: {}
exporters:
  debug: { verbosity: basic }   # swap in your backend (otlphttp/jaeger/prometheusremotewrite…)
service:
  pipelines:
    traces:  { receivers: [otlp], processors: [batch], exporters: [debug] }
    metrics: { receivers: [prometheus], processors: [batch], exporters: [debug] }
```

## 3. Runbook: confirming and recovering an AI-layer outage

> **Token-leak runbook (ingest security)**: `increase(bell_ingest_rejected_total[5m]) > 0` or an abnormal event volume for some source → delete the token on the settings page (instantly revoked) → create a new one and hand it back to the sender; traces/logs are confirmed to never record the token itself (url.path redacted).

1. **Confirm**: check `analyzers[].state` and `last_error` via `GET /api/v1/ai/status`; or the health card on the UI settings page.
2. **Nothing needs to be done to keep the alert stream alive** — degradation is designed-in behavior; notifications keep being sent (with the [AI增强降级] marker).
3. After fixing the endpoint (key / network / base_url), wait out the breaker cooldown (default 60s) for the automatic half-open probe; on success everything recovers and the marker disappears. Restarting the process also immediately resets the breaker.
4. To get self-alerts through to a person: add a rule, e.g. source=`mibee-bell` → an ops channel (scout/ntfy-ops).
5. To shut an analyzer off completely: remove the corresponding provider under settings/ai (effective after restart); `breaker_failure_threshold: -1` disables the breaker (not recommended).

## 4. Related

- Decision records: [decisions.md](decisions.md) ADR-032 / ADR-033
- [architecture.md](architecture.md) §8 Observability · [api.md](api.md) §2 admin endpoints · [data-model.md](data-model.md) §3 configuration model
