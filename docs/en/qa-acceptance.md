# Acceptance Checklist (v0.3.0 baseline)

Owner ruling 2026-12-29 (Option A): freeze `release/0.3.0-rc`, fix blockers only, verify on a clean database with this checklist; tagging/release remains an owner decision. **v0.3.0 passed this checklist on a clean database and was released on 2026-12-29; v0.3.1 shipped on top of this baseline on 2026-12-31**; the checklist remains as the regression baseline for future releases.

## 1. Fresh install
1.1 New DB shows set-password screen; after saving, lands in app and opens the setup wizard. 1.2 Wizard welcome lists channel/rule/ingest steps and can be skipped/reopened. 1.3 Channel step: type grid, save+test shows delivered; selecting an existing channel preselects it in the rule step. 1.4 Rule step updates existing `setup-default` instead of duplicating. 1.5 Ingest step shows the seeded `mibee` token with reveal URL. 1.6 Finish step sends the end-to-end test alert and confirms full chain.

## 2. Core pages
2.1 History: stat cards match `/api/v1/overview`; 2D/3D flow has identical content; source count matches Settings tokens/sources; historical entryless sources folded by default. 2.2 Notification detail: raw input vs processed output comparison; AI row reflects THIS notification only (applied/degraded/not enriched); engine notifications without EventID expand without error; delivery details visible. 2.3 Seamless infinite scroll, mark-all-read, filters, retry on error. 2.4 Rules: plain-language conditions, priority order, hit/take counts, "Why did it hit?" modal, live hit flash, real-value suggestion chips and hit logic in the editor. 2.5 Subscriptions: contrast copy, real-value chips, create-channel guidance, test/edit/delete. 2.6 Channels: health dot, test feedback, edit/delete confirmation, export/import URL, mode-aware required hints. 2.7 Settings: four tabs; no restart wording; every save applies hot.

## 3. AI & hot settings
3.1 Add L2 provider: `/api/v1/ai/status` shows it immediately; key masked with show/hide toggle. 3.2 Enabling local decision model defaults to embedded; backend rejects enabled without embedded/base_url; `min_confidence` has plain guidance and presets. 3.3 Successful AI enrichment prepends concrete summary (source + object + problem + next step) and increments tier2 usage. 3.4 Timeout/401 degrades gracefully with `[AI增强降级]` and the AI row reads "AI degraded: …"; repeated failures trip the breaker and emit an expandable "AI analyzer breaker" engine notification; delivery continues. 3.5 Telemetry/ingest/render/retention/health-check/digest all return `restart_required=false` and apply hot.

## 4. Automated regression guards
See §4 of `docs/qa-acceptance.md` for exact commands (config/API validation, overview/flow stats, read-all, hot reload, per-notification AI truth, UI source guards, match hints, flow model, install/fnOS scripts).

## 5. Pre-release manual steps (owner)
Clean-DB walkthrough with screenshots; CI green (web/lint/test coverage ≥85% total & critical packages ≥80%/builds/docker); owner tags and releases.