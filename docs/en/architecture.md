# MiBeeBell overall architecture (v0.1 design draft, for review)

[中文](../architecture.md) | **English**

> Status: **DESIGN-DRAFT** — discuss and finalize first, then build. Companions: [Pipeline design](pipeline.md) · [Channel specification](channels.md) · [Data model](data-model.md) · [API contract](api.md) · [Decision records](decisions.md) · [v0.1 task breakdown](roadmap-v0.1.md)
> Basis: project-initiation survey (2026-10-22, internal archive) §4–§6

## 1. One-sentence architecture

A single-process Go binary: **ingest layer (multi-source) → event bus (bounded, drop-oldest when full) → pipeline (silence / dedup / cooldown / escalation / L0 algorithms) → dispatcher (retry / rate limiting / audit) → channel plugins (multi-channel)**; SQLite as the cross-cutting store; REST + SSE + an embedded UI as egress.

## 2. In-process data flow

```mermaid
flowchart LR
    subgraph ingest[Ingest layer, one goroutine pool per source]
        A1[MQTT subscribe<br/>mibee/health/+ · mibee/event/+]
        A2[Webhook<br/>POST /api/ingest/webhook/{token}]
        A3[Alertmanager JSON<br/>POST /api/ingest/alertmanager]
        A4[Bark compat route<br/>POST /{key}/{title}/{body}]
    end
    A1 & A2 & A3 & A4 --> N[normalize<br/>→ model.Event]
    N --> BUS{{Event bus<br/>bounded channel · drop-oldest when full<br/>never blocks the publisher}}
    BUS --> P[Pipeline worker pool]
    subgraph pipeline[Four pipeline gates + L0]
        P1[enrich rule tagging] --> P2[silence]
        P2 --> P3[dedup<br/>merged ×N]
        P3 --> P4[cooldown window<br/>rule × source × source_ref<br/>re-open after resolved → deferred send at expiry]
        P4 --> P5[escalation timer<br/>persistent · cancellable by resolved]
        P5 -.L0 enhancement.-> P6[EWMA baseline · simagg signature aggregation<br/>common-cause grouping · dependency suppression]
    end
    P --> R[i18n template rendering<br/>zh-CN / en-US]
    R --> D[Dispatcher dispatch queue<br/>per-channel token bucket]
    D --> C1[WeCom/DingTalk/Feishu] & C2[SMTP] & C3[Telegram/Slack/Discord] & C4[Generic Webhook] & C5[Scout placeholder]
    D --> DB[(SQLite<br/>WAL · modernc)]
    P --> DB
    subgraph egress[Egress]
        E1[REST /api/v1] & E2[SSE /api/stream] & E3[/metrics Prometheus] & E4[Embedded Web UI]
    end
    DB --> E1 & E2 & E4
```

Key invariants (from ecosystem precedent, see decisions.md ADR-007):

1. **Publishers never block**: MQTT callbacks / webhook handlers only do normalize + non-blocking enqueue; on timeout the event is dropped and counted (`bell_events_dropped_total`).
2. **Recovery events pass immediately**: a resolved event, once paired, skips cooldown/dedup (it only passes the silence gate) and cancels the matching escalation timer and cooldown deferral ([pipeline.md](pipeline.md) §2.3).
3. **A failure in any pipeline stage ≠ event loss**: pipeline panic recovery falls back to sending straight to the default channel group (degraded to pipeline-less mode, recorded as an audit event).

## 3. Event lifecycle (sequence)

```mermaid
sequenceDiagram
    participant SRC as NVR(MQTT)
    participant ING as ingest.mqtt
    participant BUS as eventbus
    participant PL as pipeline
    participant DSP as dispatch
    participant CH as Channel
    SRC->>ING: publish mibee/health/cam-01 {status:"lost"}
    ING->>BUS: Event{type:health.lost, severity:error, dedup_key:"mibee-nvr/health.lost/cam-01"}
    BUS->>PL: take event
    PL->>PL: silence check → dedup window → cooldown check (rule×mibee-nvr×cam-01)
    PL->>DSP: Notification (rendered) → channel group [wecom-ops, scout]
    DSP->>CH: WeCom robot send (rate limit 18/60s, exponential backoff retry ×5)
    CH-->>DSP: 200 OK
    DSP->>DSP: delivery persisted + SSE broadcast
    Note over PL: If no resolved within the rule-level escalate_after → escalation fires<br/>severity raised to critical → escalate_to channel group
    SRC->>ING: publish {status:"restored"}
    ING->>BUS: Event{type:health.restored, resolved paired by dedup_key}
    BUS->>PL: recovery event → cancel escalation → recovery notification passes immediately
```

## 4. Package layout (aligned with NVR/Steward conventions: flat domain packages under internal/)

```
MiBeeBell/
├── cmd/mibee-bell/          # Entry point: flag parsing, wiring, graceful shutdown
├── internal/
│   ├── config/              # YAML load/validate/defaults + the encrypt-config credential-encryption subcommand
│   ├── model/               # Event / Notification / Delivery / Rule / Channel / Silence (pure data)
│   ├── eventbus/            # Bounded bus (drop-oldest when full, same semantics as the NVR eventbus)
│   ├── mesh/                # memberlist networking + claim protocol + dead man's switch (ADR-029, shipped: multi-node all-active cluster)
│   ├── ingest/              # One subpackage per source: mqtt/ webhook/ alertmanager/ bark/ + compat routes (grafana/pagerduty/simple)
│   ├── rule/                # Rule matching (source×type×severity×tags → channel group), pure functions
│   ├── pipeline/            # Processor chain + built-in gates and L0 (ewma, simagg, commoncause, dependency, ai_gate_*) — the core; pure functions, table-drivable tests
│   ├── dispatch/            # Dispatcher: retry backoff, token-bucket rate limiting, delivery audit, channel health probing
│   ├── channel/             # Channel plugins (17 types): wecom_robot/ dingtalk_robot/ feishu_robot/ smtp/ telegram/ slack_webhook/ discord_webhook/ webhook/ scout/ bark/ ntfy/ pushover/ wecom_app/ twilio/ pagerduty/ opsgenie/ line + registry.go
│   ├── ai/                  # Analyzer hook + openai_compat provider (L2, works from config alone) + decision.go (L1 remote laya) + ai/embedded (L1 embedded distilled student, compiled into the binary)
│   ├── store/               # database/sql repositories (modernc sqlite driver; postgres reserved) + migration runner
│   ├── render/              # i18n templates (go:embed templates/, zh-CN/en-US, severity mapping)
│   ├── api/                 # REST handlers + SSE + JWT auth middleware
│   ├── ui/                  # go:embed web/dist
│   └── metrics/             # Prometheus metric registration
├── web/                     # Svelte 5 + Vite SPA (dark-first, zh/en)
├── pkg/bellapi/             # The three interfaces Channel / Processor / Analyzer — the stable external contract (the import point for third-party extensions; internal/ is off-limits from outside)
├── migrations/
│   ├── sqlite/              # 001_*.sql …
│   └── postgres/            # maintained in lockstep with sqlite in the same PR (ADR-026)
├── deploy/                  # systemd unit / Dockerfile / install.sh / compose (example topologies for China and overseas)
├── docs/                    # This document set
└── .github/workflows/       # CI: go test + lint + goreleaser
```

Dependency direction (one-way, reverse dependencies forbidden): `ingest → eventbus → pipeline → dispatch → channel`; `store` is depended on only by pipeline/dispatch/api; `model` is depended on by everyone and depends on no one.

## 5. Concurrency and backpressure model

| Queue | Capacity (default) | Behavior when full |
|---|---|---|
| eventbus (ingest→pipeline) | 1024 | Drop oldest + `bell_events_dropped_total{stage=bus}` |
| dispatch queue (pipeline→channels) | per-channel 256 | Drop oldest + counter + notify the admin (optional) |
| escalation timers | persistent table `escalations`, scanned and resumed after a process restart | Never lost (persistent queue) |
| Cooldown deferrals | persistent table `cooldown_deferrals` (one row per dedup key); a runner scans for due items every 15s | Never lost (persistent queue; cancelled by a resolved on the same key) |

- SQLite: WAL mode, `busy_timeout=5s`, a single write connection (serialized write path), multiple read connections; ample headroom at the hundreds-per-day scale (survey §7 conclusion).
- **The database is migratable (ADR-026)**: repositories depend only on `database/sql`, all SQL is ANSI (unix-ms integers, TEXT JSON with application-side encode/decode, `RETURNING id`), placeholders are uniformly written `?` and converted to `$n` per dialect by a rebind layer; SQLite dialect specifics (WAL/busy_timeout pragmas) live only inside the sqlite connector. Migrating to PostgreSQL = implementing a pg connector + keeping the postgres migration directory in sync, with zero changes to repositories or the pipeline.
- Pipeline worker pool = `min(4, NumCPU)`; dispatch runs one goroutine per channel + a token bucket (channels self-report their rate limit, e.g. WeCom 20/min → conservatively 18/60s).

## 6. The config/runtime-state boundary (key design, see decisions.md OPEN-1)

```mermaid
flowchart TB
    subgraph YAML["config.yaml (bootstrap + first-run seed)"]
        Y1["server / auth / storage / ingest connections<br/>(MQTT broker, listen port)"]
        Y2["rules / channels sections<br/>(imported once on first run, only when the DB is empty)"]
    end
    subgraph DB["SQLite (the only runtime-state source, ADR-014)"]
        D1["rules table<br/>routing rules (editable in the UI)"]
        D2["channels table<br/>channel config (credentials stored enc:-encrypted, editable in the UI)"]
        D3["events / notifications / deliveries / silences / escalations"]
    end
    Y1 --> BOOT["Startup wiring"]
    Y2 -- "seed once" --> D1
    Y2 -- "seed once" --> D2
    D1 --> RUN[Runtime reads]
    D2 --> RUN
    UI["Edits from the web settings page"] -- "write back" --> D1 & D2
    UI -- "settings section written back to yaml" --> Y1
    EXP["GET /api/v1/rules|channels"] -- "JSON snapshot export (credentials masked)" --> Y3["Archive / review"]
```

## 7. Security model

- **Management plane**: a single `admin` administrator + bcrypt `auth.password_hash` (the ecosystem standard); login issues a JWT (12h); all `/api/v1/*` requires Bearer.
- **Ingest plane**: a long random token per source (carried in the path, `/api/ingest/webhook/{token}`), separate from the JWT system; the token grants only the "deliver events" permission.
- **SSE**: EventSource cannot carry headers → after login, exchange for a 5-minute short-term `stream_token` (`GET /api/stream?token=`), refreshable.
- **Credential encryption**: channel secrets/tokens are stored AES-GCM-encrypted in `channels.config_json` (`enc:` prefix); the key is generated by `mibee-bell encrypt-config` and stored in config.yaml (the same idea as the Steward vault); logs and API responses are always masked.
- **Threat-model statement** (already written in the README): with the network cut off, the official domain dead, or the company gone, every feature still works — i.e. no code path carries a hard dependency on the operator's services.

## 8. Observability

See **[observability.md](observability.md)** for details (ADR-032 AI degradation contract + ADR-033 OpenTelemetry integration).

- `/metrics` (Prometheus): `bell_events_ingested_total{source}`, `bell_notifications_total{channel,status}`, `bell_events_dropped_total{stage}`, `bell_ai_calls_total{analyzer,result}` (result includes timeout/panic/breaker_skipped), `bell_ai_breaker_state{analyzer,state}`, `bell_escalation_pending`, `bell_cooldown_deferrals_total{outcome}` (counts of "re-opened after recovery" inside the cooldown window: deferred / delivered / cancelled / discarded).
- **OTel traces** (the `otel:` config section): the span tree `bell.http → bell.pipeline → bell.gate / bell.ai.analyzer`; asynchronous channel delivery `bell.channel` is attached back to the original trace via the remote span context; W3C traceparent is propagated through every entry point; log lines inside a span automatically carry trace_id/span_id; `notifications.trace_id` links notification ↔ trace.
- **AI degradation contract**: analyzer errors/timeouts/panics never block the pipeline; a consecutive-failure breaker (fast-fail + half-open probing); every degradation is annotated on the event tags, the notification body and `notifications.ai_status`; the discovery surface = metrics + `GET /api/v1/ai/status` + UI health cards/badges + the `ai.analyzer_degraded` self-alert event.
- Structured slog logging (JSON optional); every key decision (drop / escalation / silence hit / channel degradation) carries the event_id.
- Channel health probing: N consecutive failures → state `degraded` → UI marker + optional admin notification (survey §5.4).

## 9. Deployment forms

- A single binary (`CGO_ENABLED=0`; linux/arm64 · armv7 · amd64, windows/amd64) + `deploy/` shipping systemd / Docker (ghcr) / install.sh.
- Default port `:9080` (kept clear of existing ecosystem services: NVR 9090, Steward 8080).
- Compose examples for both China and overseas topologies (survey §5.4: an overseas VPS reaches every channel; a China-based instance routes Telegram through a channel-level outbound proxy).

## 10. Extension model and quality baseline (ADR-027/028)

- **Three-axis pluggable extension**: channels (Channel) / algorithms (Processor — the four gates and L0 are themselves plugins) / AI (Analyzer as a middle entry point, never turned into a gate) + runtime HTTP plug-ins (the webhook channel, the http_enrich processor). The three interfaces live in `pkg/bellapi/` as the stable external contract — see [extensibility.md](extensibility.md) for details.
- **Mesh HA (ADR-029)**: the alerting center itself must not die — an all-active primaryless mesh + the claim protocol + a dead man's switch, landed in v0.2 M6; v0.1 reserved `events.node` and the `mesh:` config section — see [mesh.md](mesh.md) for details.
- **Development discipline**: TDD red-green-refactor; overall `internal/` coverage ≥85% (≥80% for critical packages); a curated golangci-lint set + go vet + cross-compile smoke tests are all hard CI gates — see [quality.md](quality.md) for details.
