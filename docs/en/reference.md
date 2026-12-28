# Single source of truth reference (concepts / defaults / endpoints / version / license)

> v0.3 (#121): if another document or the UI disagrees with this table, this table wins (and the other doc should be fixed via issue/PR).

## Version and license

| Item | Fact |
|---|---|
| Current version | v0.3 in development (Unreleased, breaking changes allowed — see CHANGELOG); latest public release v0.2.1 (2026-12-10) |
| License | **AGPL-3.0-only** (`LICENSE`; ADR-003/011); closed-source embedding requires written permission from the copyright holder — not a second open-source license |
| Admin model | Single admin (ADR-010/015); teams are scoped by `source`, cross-site works via federation (multiple instances) — not a multi-tenant account system |
| Channel types | 18 registered types = 17 message channels (incl. the plugin pilot `sms_aliyun`) + `bell-forward` federation reporter |
| Channel modes | `broadcast` (default; recipient required; usable by rules/escalations/digest/health checks) and `template` (per-person subscription template only; recipient supplied by subscription overrides; forbidden in rules/escalations/digest/health checks) |
| Built-in pipeline chain | 10+ Processors: ewma_tagger → routing → silence → persist_filter → dedup → cooldown → simagg → common_cause → dependency_suppress → enrich → dispatch (`http_enrich` appends) |
| AI boundary | AI is never a gate (ADR-036 repealed in v0.3): annotations / rewrite / correlation / NL-query assistance only |

## Defaults

| Config/field | Default | Notes |
|---|---|---|
| `rule.cooldown_seconds` | 300 | Cooldown window (seconds) |
| `rule.dedup_seconds` | 60 | Dedup window (seconds) |
| `rule.persist_filter` | **1** | warning and below need N points in 10 minutes; 1 = notify on first (global default; raise explicitly to debounce) |
| `rule.notify_resolved` | **true** | Recovery notifications (ADR-017; omission defaults to true, explicit false is honored) |
| `rule.priority` | 100 | Lower wins |
| `rule.escalate_after_seconds` | 0 | 0 = no escalation |
| Retention | events 30d / notifications 90d / deliveries 30d / stale_sources 30d | `0` = keep forever; `stale_sources` cleans tokenless sources |
| `ai.daily_budget` | 0 (off) | Daily tier-2 call budget |
| `ai.rewrite.enabled` | false | Pre-delivery text rewrite |
| `federation.accept.max_duration_hours` | 24 | Cap on pushed silence duration; cron windows rejected unless `allow_recurring: true` |
| Ingest token protocols | new tokens default to `["webhook"]` | Explicit set; empty = accepts nothing (no more "empty = all protocol" legacy) |

## Endpoints (v0.3 ingest surface)

| Endpoint | Description |
|---|---|
| `POST /hook/{token}` | The single universal ingest entry (protocol-set gate, 4 MiB, per-token rate limit) |
| `POST /api/ingest/heartbeat/{token}` | Dead-man's-switch heartbeat (a recovering beat publishes the paired resolved event) |
| `POST /api/ingest/federation/silence` | Member accept surface (off by default; origin allow-list + duration cap) |
| Old `/api/ingest/webhook/{token}` | **Removed in v0.3** (404) |

## Document map

- API contract: [api.md](api.md) · Pipeline: [pipeline.md](pipeline.md) · Channels: [channels.md](channels.md) · Data model: [data-model.md](data-model.md)
- Multi-team/federation: [multi-tenant.md](multi-tenant.md) · P2 (implemented): [p2-design.md](p2-design.md) · AI: [ai-roadmap.md](ai-roadmap.md) · ADRs: [decisions.md](decisions.md)
