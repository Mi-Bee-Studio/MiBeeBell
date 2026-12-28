# MiBeeBell (蜂铃)

**English** | [中文](README.zh-CN.md)

<p align="center">
  <img src="web/public/favicon.svg" width="120" alt="MiBeeBell logo" />
</p>

[![CI](https://img.shields.io/github/actions/workflow/status/Mi-Bee-Studio/MiBeeBell/ci.yml?style=flat&label=CI)](https://github.com/Mi-Bee-Studio/MiBeeBell/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white)](https://go.dev/)
[![Svelte](https://img.shields.io/badge/Svelte-FF3E00?style=flat&logo=svelte&logoColor=white)](https://svelte.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-003B57?style=flat&logo=sqlite&logoColor=white)](https://www.sqlite.org/)
[![MQTT](https://img.shields.io/badge/MQTT-660066?style=flat)](https://mqtt.org/)
[![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white)](https://www.docker.com/)
[![ARM](https://img.shields.io/badge/ARM-0091BD?style=flat&logo=arm&logoColor=white)](https://www.arm.com/)
[![Coverage](https://img.shields.io/badge/Coverage-85%25%2B_gate-2ea44f?style=flat)](docs/en/quality.md)
[![License: AGPL-3.0-only](https://img.shields.io/badge/License-AGPL--3.0--only-blue?style=flat)](LICENSE)
[![Contributors](https://img.shields.io/github/contributors/Mi-Bee-Studio/MiBeeBell?style=flat&label=Contributors)](https://github.com/Mi-Bee-Studio/MiBeeBell/graphs/contributors)

A lightweight self-hosted alert hub (the notification backbone of the MiBee ecosystem): **events in (generic Webhook / MQTT / Alertmanager-compatible / PagerDuty Events v2-compatible / Grafana native / simple JSON (ntfy·Gotify shape) / Bark-compatible route — seven ingest endpoint types, see the [Ingest Guide](docs/en/ingest-guide.md)) → dedup / cooldown / escalation / silence → notifications out (multi-channel for China and abroad)**.

> Status: the project kicked off on 2026-10-23; **v0.2.1 has been released (2026-12-10, the first public release — see Releases)**.
> Rationale: the 2026-10-22 internet-wide survey and build-it-ourselves assessment.

## Why MiBeeBell (the survival niche)

Conclusion of the 2026-10 internet-wide survey (re-checked 2026-12; comparison limited to single-binary self-hosted shapes): no open-source project simultaneously occupies all of the following positions —

| Capability | ntfy | Gotify | Nightingale | Alertmanager | **MiBeeBell** |
|---|---|---|---|---|---|
| Single binary + SQLite, runs on a Raspberry Pi | ✅ | ✅ | ❌ needs MySQL+Redis | ✅ | ✅ |
| Alert pipeline (dedup/aggregation/cooldown/silence/escalation) | ❌ | ❌ | ✅ | ✅ | ✅ |
| Chinese channels (WeCom/DingTalk/Feishu) | ❌ | ❌ | ✅ | ❌ | ✅ |
| MQTT ingest as a first-class citizen | ❌ | ❌ | ❌ | ❌ | ✅ |

Meanwhile, the space is in a window of turmoil: Opsgenie has announced it shuts down in December 2027 (Atlassian only points customers to Jira Service Management), Grafana OnCall's self-hosted edition was archived (2026-03), and PushDeer is feature-frozen — **"a lightweight self-hosted alert center that is still alive" has itself become a scarce label**.

## Design iron rules (from competitor post-mortems)

1. **Truly self-hosted = zero cloud dependency**: no feature relies on the operator's cloud service as a relay; channel credentials all land on the user's local disk. Every feature of this software remains fully usable in all three scenarios: **the network is cut off, the official domain goes dark, the company disappears**.
2. **One codebase, open source is the product**: fully open-sourced under AGPL-3.0, no community-edition/enterprise-edition dual track.
3. **Replaceable channel layer**: one channel, one file, one interface; when any channel platform changes its policy, only that adapter dies, not the project.
4. **AI only augments, never gates**: the pure-algorithm L0 layer is always on; L1/L2 are pluggable and can be turned off; what degradation loses is the "augmentation", never the event.
5. **Minimal maintenance surface**: no monitoring, no probing, no on-call scheduling, no first-party mobile client.

## Milestones (delivered)

| Version | Delivered | Verified by |
|---|---|---|
| **v0.1** | MQTT + generic webhook + Alertmanager-compatible + Bark-compatible-route ingest; WeCom/DingTalk/Feishu/SMTP + Telegram/Slack/Discord channels; dedup/cooldown/silence; the full L0 algorithm layer; SQLite history + SSE + embedded UI (rules/channels/history) | Camera goes offline → WeCom/TG receive it without duplicate spam; Raspberry Pi 3B resident memory < 80MB; 30 motion-detection alerts in 30 seconds → 1 aggregated notification |
| **v0.2** | escalation chains; Bark/ntfy/Pushover channels; notification center API (any client can pull notifications and read state); per-channel outbound proxy; /metrics | An external client pulls notifications and marks them read; a China-side instance sends to TG successfully via proxy |
| **v0.3** | ✅ **delivered** — three tracks: **① channels (2026-10-30)**: paid critical channels (Twilio SMS / PagerDuty Events v2 / Opsgenie), WeCom app messages (`wecom_app`), LINE Messaging API — **18 channel types** (incl. the plugin-framework SMS pilot `sms_aliyun`), see [channel adapter spec §2b](docs/en/channels.md); **② AI enhancement pack** (~~L1 embedded clustering~~ → **delivered early as the L1 System One decision model: embedded distilled student + remote laya, two form factors**; L2 LLM summaries via openai_compat), plus per-channel rewrite styles and nl-query multi-turn follow-ups + cross-source correlate (#68); analyzer-level circuit breaker/isolation/annotation + OTel end-to-end tracing (see the [observability doc](docs/en/observability.md)); **③ ingest-layer rework (2026-12, breaking)**: universal `/hook/{token}` — one URL, nine payload protocols auto-detected with per-protocol response envelopes, per-token protocol sets, a seeded default token with JWT-gated reveal; the five unauthenticated global endpoints and the fixed robot routes were **removed** (senders repoint to /hook); compat robot entries take over IM-bot webhooks natively (platform envelopes, optional signing); see [api.md](docs/en/api.md) and the [ingest guide](docs/en/ingest-guide.md) | Full channel coverage domestic and abroad; overseas channels reachable from real devices via proxy (Telegram verified 2026-12-16; Twilio/LINE/Opsgenie real-device acceptance is operator validation with paid accounts); AI circuit-breaker drill passed; PWA M1 offline push **deferred by ruling** (plain-LAN HTTP posture — mobile offline push covered by the ntfy/Bark channels; revisit only if the deployment moves to HTTPS) |
| **v1.0** | Notification grouping with per-person routing, multi-Bell federation, bilingual Chinese/English docs, GitHub Release + Docker + install.sh (**the release surface has landed**: three-architecture images + a checksum-verifying one-step install script, see [User Guide §1](docs/en/user-guide.md)); ✅ **going public — done (open-sourced 2026-12-10)** (P2 has landed per the owner review of the [P2 design discussion draft](docs/en/p2-design.md): per-person subscriptions M0+M1 (subscription-layer fan-out / quiet-hours summaries / escalation @persons / per-person views, [api.md §2.9](docs/en/api.md)), federation M0 (the bell-forward channel, federation section of [multi-tenant.md](docs/en/multi-tenant.md)), and PWA M0 (manifest + in-page browser notifications + deep links); federation M1 (cross-site silences) has landed; PWA M1 (offline push) stays deferred — see the v0.3 row) | Zero-cost onboarding for users in China and abroad |

## Tech stack

Go 1.27 · `CGO_ENABLED=0` single binary · [modernc.org/sqlite](https://github.com/modernc.org/sqlite) (pure Go) · paho.mqtt.golang · Svelte 5 + `go:embed` embedded UI · AGPL-3.0

```bash
go build -o mibee-bell ./cmd/mibee-bell
./mibee-bell -listen :9080
curl http://127.0.0.1:9080/healthz
```

**Admin password**: the first time you open the web UI you land on the "Set admin password" page (≥8 characters; the hash is stored in config.yaml, and it can be changed anytime later in settings); the CLI alternative is `./mibee-bell hash-password` and filling in `auth.password_hash` by hand. While no password is configured, API login returns `setup_required` and sign-in is disabled.

**Setup wizard**: pops up automatically after the password is set, and wires up the whole alert pipeline in four steps — create a channel (a test message is sent on save) → create a fallback rule → generate a push token (with a copyable `curl`) → send a test alert with one click for an end-to-end self-check (real-time confirmation flows back over SSE). Each step can be skipped; the "Setup progress" card in the Notification Center keeps guiding you until all four items are in place.

**Source heartbeat monitoring (dead man's switch)**: when a device goes offline it usually stops pushing anything — set a heartbeat timeout on an ingest token and have the source periodically `POST /api/ingest/heartbeat/<token>`; on timeout an error-level alert is raised automatically and travels the normal pipeline (rules/silences/channels apply as usual), and a recovery is auto-paired as resolved; no alert before the first heartbeat. Metrics: `bell_heartbeat_*`.

**Scheduled digest (daily report)**: every day at a set hour, yesterday's notifications are aggregated (severity breakdown / top sources / critical entries) and sent straight to the selected channel — the report bypasses the rule pipeline; it is skipped automatically when there are fewer than N items; it is never re-sent after a restart (the day's slot is persisted); a "Test send" is supported for instant verification. Metric: `bell_digest_sent_total{channel,result}`.

**Automatic channel health checks**: the delivery path only learns a channel's health from real traffic — enable scheduled checks under Settings → System & retention (off by default, minimum interval 5 minutes), so that even in quiet periods you catch channels whose credentials have expired or been revoked; failure/recovery automatically raises a self-alert (paired via the same dedup key), and the result updates the health dot on the channel card. Metric: `bell_channel_checks_total{channel,result}`.

## AI capabilities (all off by default; faults trip the circuit breaker automatically and alerts still go out)

- **Triage annotations**: L1 local decision model (compiled into the binary, zero external calls) + L2 cloud LLM (OpenAI-compatible endpoint, daily budget + circuit breaker + cache); summaries/tags/degradation hints only annotate, never intercept
- **AI Q&A queries**: query history in the Notification Center with one sentence ("yesterday's critical alerts from the cameras") — the LLM only translates the filter and **never touches alert content**
- **Root-cause correlation**: recent alerts are clustered into event groups plus a one-line most-likely cause (algorithmic clustering + optional LLM annotation)
- **Message rewriting**: before delivery, an LLM rewrites the text to be concise and actionable; the original stays in the database forever, and failures fall back to the template
- **Pipeline intervention (high risk, ADR-036)**: AI takes part in suppress/aggregate/dispatch decisions — all off by default; shadow mode records decisions first without executing, the UI shows a red risk warning per item, fail-open (an AI fault never swallows an alert), and every decision is fully audited (SSE + Prometheus)
- **Detection-bridging presets**: any HTTP service that speaks the Bell tagging contract (e.g. NVR AI detection) can inject its detection-result tags into notifications

See the [AI capability matrix](docs/en/ai-roadmap.md) and the [ADRs](docs/en/decisions.md) (ADR-031/032/036/037) for details.

## Quick verification (v0.1 design goal)

```bash
curl -X POST "http://192.0.2.10:9080/api/ingest/webhook/steward-xxxx" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"warning","title":"Living-room camera offline",
       "body":"NVR-01 has been unreachable for 10 minutes","source_ref":"cam-livingroom"}'
```

## Documentation

Every document exists in English and Chinese: the language switch sits at the top of each page, and the English tree lives in [docs/en/](docs/en/) (terminology in the [glossary](docs/en/glossary.md)).

**User side:**

- [User Guide](docs/en/user-guide.md) (installation / first-run setup / interface tour / ingest / FAQ; ships with every release)
- [Upgrade & Migration Guide](docs/en/upgrade.md) (backup / upgrade / cross-machine migration)
- [Troubleshooting Manual](docs/en/troubleshooting.md) (an expanded runbook organized by symptom)

**Design & development side (finalized at the 2026-10-23 owner review; the full ADR set is in the decision record):**

- [Overall architecture](docs/en/architecture.md) · [Pipeline design (gates + L0 algorithm layer)](docs/en/pipeline.md) · [Channel adapter specification](docs/en/channels.md)
- [Extensibility architecture (channel/algorithm/AI integration models)](docs/en/extensibility.md) · [Quality spec (TDD + 85% coverage gate)](docs/en/quality.md) · [Mesh high-availability design](docs/en/mesh.md)
- [Data model & configuration](docs/en/data-model.md) (incl. PostgreSQL migration constraints) · [API contract](docs/en/api.md) · [v0.1 task breakdown](docs/en/roadmap-v0.1.md)
- [Ingest Guide](docs/en/ingest-guide.md) (seven ingest endpoint types + the Bell envelope contract + an adaptation matrix for industry systems)
- [Observability](docs/en/observability.md) (OTel integration + the AI degradation contract and circuit-breaker runbook)
- [Decision records (ADR)](docs/en/decisions.md) · [AI capabilities (L0/L1/L2 + controlled intervention)](docs/en/ai-roadmap.md) · [Embedded decision model](docs/en/decision-model.md)
- [Integration guide: MiBeeNvr](docs/en/integrations/mibeenvr.md) (direct alert ingest + recommended rule pack) · [Multi-team access conventions](docs/en/multi-tenant.md)

## License

Dual-licensed. Copyright (c) Mi-Bee Studio.

- **AGPL-3.0-only** — the default for everyone: use it, modify it, self-host it, redistribute it. Any modification you distribute must stay AGPL-3.0 and open.
- **Commercial / OEM license** — embedding MiBeeBell (or derivatives) into closed-source firmware, appliances or products is **reserved to the copyright holder** and is not granted by AGPL. Third parties need prior written approval from Mi-Bee Studio — open a GitHub issue labeled `licensing` to start that conversation.

By contributing you agree that your contributions are licensed under AGPL-3.0-only and may additionally be relicensed by the copyright holder under the commercial terms above.
