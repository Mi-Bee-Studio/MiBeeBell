# v0.1 task breakdown (design locked 2026-10-23 — start work from here)

[中文](../roadmap-v0.1.md) | **English**

> **Development discipline (ADR-027, mandatory)**: TDD throughout (red-green-refactor; every task starts with a failing test); the coverage gate must pass before every milestone merge (`internal/` overall ≥85%; pipeline/rule/dispatch/store/ingest each ≥80% per package); lint/vet/coverage are all hard CI gates — see [quality.md](quality.md).
>
> Overall acceptance (from research §4.11 + §8.8):
> 1. Camera offline → WeCom/TG receive the notification without repeat bombardment (cooldown in effect);
> 2. Raspberry-Pi-class hardware resident memory < 80MB;
> 3. **30 same-source events in 30 seconds → 1 aggregated notification**;
> 4. The whole chain verifiable with a single curl (webhook ingest → delivery to both channels + delivery audit visible).

## M1 Foundation (~1 week)

| Task | Output |
|---|---|
| Config layer | `internal/config`: load/defaults/validation (fail-fast) + `hash-password`, `encrypt-config` subcommands |
| Storage layer | `internal/store`: database/sql dialect abstraction (rebind `?`→`$n`, connector interface sqlite/postgres) + dual migration directory 001 + repositories for every table + unit tests (file-backed SQLite, not an in-memory DB) |
| Skeleton assembly | `cmd/mibee-bell`: config→store→bus→pipeline (Processor chain)→dispatch assembly, graceful shutdown, slog |
| Engineering | Makefile (build/test/lint/check), GitHub Actions (lint→vet→test+coverage gate→build matrix), golangci-lint config, the three `pkg/bellapi` interfaces finalized |

**Acceptance**: starts healthy on an empty config; migrations idempotent; CI green.

## M2 Ingest layer (~1 week)

| Task | Output |
|---|---|
| Event bus | `internal/eventbus`: bounded, drop-oldest on overflow, drop counters |
| webhook ingest | token validation, generic JSON → Event, 202 semantics |
| Alertmanager ingest | native JSON parsing, firing/resolved pairing (groupKey→dedup_key) |
| MQTT ingest | paho subscribing to `mibee/health/+` and `mibee/event/+`, allowlist mapping (OPEN-12), reconnect backoff on disconnect |
| Bark compat route | `/{key}/{title}/{body}` + parameter pass-through |

**Acceptance**: events injected from the four source kinds are visible in the `events` table with consistently normalized fields; an MQTT broker disconnect does not panic and reconnects automatically.

## M3 Pipeline (~1.5 weeks, the core)

| Task | Output |
|---|---|
| Processor chain | `pkg/bellapi.Processor` interface landed + chain assembly (three Stages, registry, config ordering) — the four gates and L0 all implemented as plugins |
| Rule engine | match (source/type/severity_gte/tags subset) → channel group; priority conflict resolution |
| Four gates | silence (incl. cron windows) → dedup (first/summary modes) → cooldown (rule×source_ref, persistent last_triggered_at) → escalation (persisted timers + resolved cancellation) |
| L0 algorithms | sustained-N filter, DTW aggregation, common-cause grouping (zone/upstream keys), dependency suppression (tags.depends_on), EWMA frequency tagging |
| Degradation fallback | panic recovery → send directly without the pipeline + audit event |

**Acceptance**: table-driven unit tests green for every gate; the 30-events/30s stress run converges to 1; escalation recovers across a restart.

## M4 Dispatch and channels (~1 week)

| Task | Output |
|---|---|
| Dispatcher | exponential-backoff retries, per-channel token bucket, delivery audit, health probing, daily budget |
| 8 channels | wecom/dingtalk/feishu/smtp/telegram/slack/discord/webhook + scout placeholder (three httptest mock cases per channel) |
| Rendering | i18n template matrix (severity×family×lang), snapshot links, timezone |

**Acceptance**: WeCom + TG receive on real devices (including ×N aggregation and snapshots); an event storm under rate limiting loses no critical notifications (queued, not blocked).

## M5 Exits and release (~1 week)

| Task | Output |
|---|---|
| REST API | the full endpoint set of api.md §2 + JWT middleware |
| SSE | /api/stream + stream_token + Last-Event-ID resume |
| Web UI | Svelte 5: a login page plus three pages — history (incl. silence management), rules, channels; dark theme; zh/en |
| Observability | full /metrics set + Grafana dashboard JSON (deploy/) |
| Release | goreleaser five platforms, Docker (ghcr), systemd, install.sh, bilingual docs (README.zh/en) |

**Acceptance**: end-to-end drill green on a Raspberry-Pi-class small host + a measured screenshot of resident memory < 80MB; **all 4 overall acceptance criteria pass**.

---

Cadence: M1–M5 run serially (the reality of one maintainer's bandwidth). **Tagging / release is the owner's call** (2026-10-23 instruction: the agent must not tag on its own; completing a milestone means commit and push only — a tag is cut only when the owner decides it is worth releasing).

## v0.2 preview: M6 = Mesh HA (ADR-029)

New hard requirement added by the owner on 2026-10-23, "alert notification must not go down": memberlist clustering + the claim lease protocol + a dead man's switch + silences sync; acceptance = killing the primary notification node does not interrupt notifications. Full design in [mesh.md](mesh.md); v0.1 already reserves the architecture (the `events.node` field, a fail-fast `mesh:` config section).

## v0.2 continued: M7 = channel credential encryption at rest (ADR-030)

Paying down the hard-constraint debt left over from v0.1 ("all credentials stored encrypted locally"): `internal/secret` (AES-256-GCM, self-describing `enc:` prefix) + encrypt/decrypt on writes and reads in the store layer + `crypto.key`/`MIBEEBELL_KEY` + the `mibee-bell encrypt-config` subcommand for migrating existing data. Acceptance: migration idempotent; no key = plaintext pass-through; wrong key = fail-fast; API always masked; the delivery path receives decrypted config. Next, M8 = the Scout notification-center API (api.md §4).

## v0.2 continued: M9 = the http_enrich processor (the ADR-028 runtime HTTP axis)

An `enrich:` config block hooks external tagging/summary services in, config-only: POST the event → `{"tags":{},"summary":""}`, tags appended without overwriting, summary prepended to the body, timeout/failure fail-open (10s default), visible via the `bell_enrich_total{instance,result}` metric. Acceptance = after an external microservice tags, notifications carry tags+summary.

## v0.3 pulled forward: M10 = the AI enhancement pack L2 (ADR-031)

The `internal/ai` openai_compat Analyzer (chat/completions with strict JSON output) + the five enrich hook-point mechanisms (budget circuit breaker / cluster-key cache / structural funnel). Acceptance = end-to-end against a mock OpenAI endpoint: AI summary/tags/downgrade hints take effect, cache hits, the budget-exhausted event fires; a real provider (DeepSeek etc.) works as soon as the owner configures it. The L1 local model stays reserved.
