# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[semantic versioning](https://semver.org/).

## [0.3.1] — 2026-12-31

### Added

- **13 new notification channels** (v0.3.1 batch): `qqbot` (QQ official bot
  active push to group/user openids, token cache + permanent/retryable err_code
  classification), `gotify` (self-hosted push, severity→priority, recovery caps
  at 3), `home_assistant` (notify service with per-person target), `mqtt_out`
  (outbound MQTT publish — one-shot connect→publish→disconnect, severity→QoS,
  closes the LAN loop), `matrix` (txnId idempotent sends), `dingtalk_app` /
  `feishu_app` (enterprise-app direct-to-member, cached app tokens with
  refresh-once), `apprise_api` (thin bridge to a user-run Apprise instance —
  200+ formats without breaking the single-binary rule), `sms_tencent`
  (TC3-HMAC-SHA256 signed, pure stdlib, no SDK), `wechat_mp` (mini-program
  subscribe message — one authorization delivers one message, template field
  mapping with placeholders), `twilio_voice` (TwiML voice calls for the
  escalation chain), `issue` (GitHub/GitLab auto-filing: faults open
  `[<dedup_key>]` issues, recoveries comment + close the matching one), and the
  experimental `clawbot`.
- **Experimental `clawbot` channel** (research 2026-12, the ClawBot/iLink
  reply-context model): rewritten against the real iLink bot protocol. The
  only channel that cannot cold-start — the platform lets a bot reply only
  inside a window the user opens by messaging it first (24h, ~10 replies per
  inbound). The stateful half lives in the core: the `internal/clawpoll`
  runner saves the per-bot `getupdates` cursor into `claw_cursors` (migration
  019, sqlite+postgres), persists reply contexts into `claw_sessions`
  (migration 018) and pauses a bot for one hour on the iLink `-14` account
  pause; the adapter stays stateless (consume one quota slot, send, refund on
  failure) through the injected `SetClawSessions` store — the same pattern as
  the SMTP quota limiter. Private text chat only, single binding per bot;
  pair it with a real delivery channel.
- **QR-code channel onboarding** (`clawbot` / `qqbot`): server-driven scan-to-bind
  flows with `/api/v1/channels/qr/start`, the status snapshot, verification-code
  submission and cancel endpoints. ClawBot drives iLink QR login (QR refresh,
  redirect host, verification code, expiry/block caps), QQ official bot creates
  and polls a bind task and decrypts the AES-256-GCM packaged bot secret.
  Confirmed credentials are saved automatically (merged into an existing channel
  when `channel_id` is given) and never appear in API responses; the channels
  page adds a categorized, searchable, foldable type picker (categories are
  collapsed by default with an expand/collapse-all control; search
  auto-expands matching categories) plus the QR modal. ClawBot send errors
  and the QR success toast explain that the user must message the bot in
  WeChat first to open the 24h reply window; long descriptions in item cards
  wrap instead of being clipped by the global button nowrap rule.
- **Per-channel daily budget** (the `daily_budget_events` config key, now
  implemented): channels trip at N delivered events per local day — the
  dispatcher counts distinct sent notifications from the deliveries ledger,
  skips + audits (`skipped:daily_budget`) without blocking other channels, and
  fails open on ledger errors. UI fields added on the paid channels (twilio,
  twilio_voice, sms_aliyun, sms_tencent, wechat_mp).
- All new channels follow the plugin framework (manifest + factory + recipient
  keys + plugintest conformance); `secret_key` joined the at-rest encryption
  key list; UI schemas, the interface conformance suite and the bilingual
  channel docs cover the whole batch.
- **Channel message polish**: QQ official bot `msg_type=0` content is now
  plain text (the JSON-wrapped `{"content":...}` envelope was shown literally
  by QQ); both QQBot and ClawBot separate title and body with a blank line;
  the manual channel-test message now names the channel/type and timestamp
  instead of the bare `channel test` line.
- **Docs & user guide refresh**: new sections for the foldable channel-type
  picker, QQ/ClawBot QR onboarding and the MiBeeNvr / MiBeeSteward
  integrations with redacted screenshots; new bilingual MiBeeSteward
  integration guide; fixed broken English screenshot paths and the
  MiBeeNvr integration image links.

### Fixed

- **Recovery notifications now carry an AI summary**: `resolved` events reach
  the `enrich` stage after the silence gate, so recoveries get a human summary
  of what came back (grounded in the original L0 text below it). A separate
  `resolved|` cache namespace prevents the firing alert's summary from being
  served for the all-clear, and AI failure/timeout/budget exhaustion still
  degrades to the L0 body without changing the original severity.
- **Overview flow graph panic**: `FlowStats` reused one `rows` variable with
  a deferred close; when the second query failed (e.g. the dashboard request
  was canceled mid-load) the deferred close hit a nil `*sql.Rows` and panicked
  in the HTTP handler. Each query now owns and closes its own rows and returns
  the error cleanly.
- **Daily digest quiet days & failure logging**: once the due hour is reached,
  a quiet yesterday below `min_count` is recorded as handled instead of being
  re-queried and logged every minute for the rest of the day; a delivery that
  reached zero channels now logs a warning (and retries) rather than claiming
  `digest delivered`.

## [0.3.0] — 2026-12-29

### Added

- **AI enrichment that says what happened, and to which alert**: the L2
  (OpenAI-compatible) system prompt now requires every summary to name the
  source/source_ref, the real object/location/metric from the event, the
  concrete problem, and an actionable next step; vague title restatements
  and downgrade hints for hardware/offline faults are forbidden. The tier-1
  embedded decision model explains its confidence threshold, ships 0.6/0.7/0.85
  presets and defaults to embedded when enabled. History shows real analyzer
  status plus per-notification AI truth (AI applied / degraded / not enriched)
  instead of a global label, and separates the AI summary from the original
  body in the raw-vs-processed comparison.

- **Release-ready self-hosted UX**: every settings section applies hot (no
  restart banner or copy); selector forms derive real-value suggestion chips
  from the live instance, explain AND/priority/take-over semantics, preview
  hits live, and offer a "Why did this rule match?" breakdown; notifications
  compare raw input vs processed output; the flow graph is available in 2D
  and 3D with fullscreen, zoom, pan, reset and auto-rotate, folding idle
  entryless sources by default; channel fields show mode-aware required /
  optional labels; all visible severity, gate, delivery, recipient,
  escalation and AI-health enums are localized with plain explanations.

- **QA acceptance baseline**: `docs/qa-acceptance.md` (+ en) records the
  clean-database RC checklist, and the repo carries regression guards for
  the bugs found during real-browser acceptance (see Fixed below), including
  Go config/API validation tests, pipeline hot-reload tests, Vitest unit
  tests and source-level UI regression guards.

- **Universal smart ingest entry `/hook/{token}`**: one token-authed
  URL accepts every supported payload shape — feature detection routes each
  request to the matching decoder (Bell envelope, Alertmanager, Grafana,
  PagerDuty Events v2, ntfy/Gotify simple JSON incl. ntfy header mode, Bark
  path/JSON form, Feishu / WeCom / DingTalk robots) and the response is
  written back in the detected protocol's own envelope, so repointed
  senders' error handling keeps working. **Protocol sets are per token**
  (migration 014 `ingest_tokens.protocols`) and grouped by coexistence in
  the UI: the seven protocols whose feature detection never collides
  render as lit-up multi-select tags, while WeCom/DingTalk — whose minimal
  text is byte-identical — form a radio pair (pick one, or neither).
  Default `webhook` = the MiBee internal envelope only; existing tokens
  backfill to ALL protocols so upgrades change nothing. The
  byte-identical WeCom/DingTalk minimal text/markdown case resolves via
  the token's enabled set (both enabled = WeCom default, tagged
  `compat.ambiguous`); DingTalk sign mode and Feishu X-Lark signature
  verification work unchanged on the hook. The seeded default token never
  carries the token value into tags (Bark key leak fixed by
  construction), and `/hook/***` + heartbeat paths join trace url.path
  redaction.

- **Built-in default ingest token on first boot**: a fresh install
  seeds `mibee` (source `mibee`, protocols `["webhook"]` — the MiBee
  internal envelope contract) with a random `bell_` value; a meta flag
  makes the seeding exactly-once (deleting it is honored, no resurrection).
  The management API gains `protocols` on token create/list/update and a
  JWT-gated `POST /api/v1/ingest-tokens/{id}/reveal` (for rows whose
  create-time one-shot display is gone — in practice the seeded default).
  Settings/wizard rework: the token card shows the enabled protocol chips
  plus a "Show full URLs" reveal (universal hook URL, MiBee internal URL,
  heartbeat) with per-URL copy; the ingest switches card is gone with its
  endpoints.

### Fixed

- **Real-browser acceptance blockers**:
  - ToastHost's `{#each list as t}` shadowed the i18n `t()` helper, so any
    toast threw "t is not a function" and broke the surrounding render.
  - Enabling the local decision model without picking embedded/remote saved
    a silent no-op; UI now defaults to embedded and config/API validation
    rejects enabled with neither embedded nor base_url (HTTP 400). Legacy
    no-op configs normalize to embedded on load so upgrades still boot.
  - AI settings hot reload rebuilt the runner with an AIConfig missing
    `OnAnalyzerDegraded`, silently dropping the "AI 分析器熔断" self-alert
    after any AI setting save; startup and hot reload now share
    `aiRunnerConfig()` with a Go regression test.
  - History claimed "AI applied" for notifications with no AI output and
    engine notifications without an EventID crashed when expanded; both
    are guarded and covered by tests.

- **History header cards went blank** (#100 regression): `/api/v1/overview`
  speaks snake_case (`notifications_today` / `notifications_critical_today`
  / `notifications_unread`) but the page consumed `{today, critical,
  unread}` directly, so 今日通知/未读/严重告警 rendered empty; the response
  is now mapped (App.svelte's unread badge was already correct).

- **Data-flow graph resurrected dead sources** (#100 follow-up, owner
  ruling 2026-12-28): the source tier now folds sources with no traffic in
  the last 7 days server-side (`GET /api/v1/flow/stats?window_days=N`,
  default 7, `window_days=0` disables; folded count lands in the new
  `pruned_sources` field and the footer note). On top of the fold, the
  daily retention janitor **purges entryless sources idle past
  `storage.retention.stale_sources` (default 30d, `0` = off)** —
  notifications with their deliveries/escalations/fan-out ledger and their
  events are deleted whole; token-backed sources and feedback-pinned rows
  are never touched (new store purge with tests). Settings → System &
  retention gains the matching field.

### Changed

- **AI pipeline intervention removed (v0.3, #123)**: ADR-036 gates
  (`ai.gates` config, suppress/aggregate/dispatch processors, `ai_gate` SSE
  events, `bell_ai_gate_total`, settings UI block, flow-graph gate particles
  and docs) are gone; AI is never a gate — annotations, rewrite, correlate,
  nl-query and vision-bridge remain. Removed settings keys are ignored.
- **Channel modes broadcast vs template (#111, v0.3 breaking)**: every
  channel carries an explicit `mode` (`broadcast` default, `template` for
  per-person subscription destinations only; migration 015 classifies legacy
  rows by recipient presence). Broadcast channels validate recipient fields at
  creation; template channels reject rule/escalate_to/digest/health-check use
  and `/channels/{name}/test` points to subscription testing; subscription
  overrides must cover template recipients. Wizard creates broadcast channels
  only.
- **Setup guide idempotent + diagnosed (#108)**: wizard updates an existing
  `setup-default` rule, preselects existing channels, lets the seeded default
  token drive the self-test via `/reveal`, exposes `/api/v1/setup/status`
  (server-side completion/dismissal) and `/api/v1/setup/diagnose` (gate +
  reason for the latest test event), fixes the timeout copy to 25s, adds
  "Skip this step" and unsaved-input guards on every step.
- **Defaults & docs single source of truth (#121)**: removed the misleading
  `dedup_key` silence parameter (explicit `global:true` or match-scoped;
  old param returns 400 `dedup_key_removed`); `persist_filter` default is 1
  everywhere; `NotifyResolved` defaults to true but explicit false is honored;
  `GET /notifications?severity=` implemented; AI query `total` is the full
  match count; invalid `day_start_ms` returns 400; cron silences count as
  active in overview; added `docs/reference.md` (+en) and cleaned version /
  channel count / license / p2-design drift.
- **Removed the legacy `/api/ingest/webhook/{token}` ingest route** (v0.3
  breaking): every sender now uses `/hook/{token}` with its per-token
  protocol gate (4 MiB body limit, shared limiter). Token protocol sets are
  explicit — an empty set accepts nothing (no "all protocols" default);
  PUT distinguishes an omitted key (keep) from an explicit `[]` (lock out).
  Recovery events are paired by `dedup_key` and clean up escalations/dedup
  before rule matching; alert payloads with a `bot_secret` token reject
  unsigned shared WeCom/DingTalk shapes. Quiet-hours summaries and the
  subscription ledger now ride the dispatcher (`queued` → `sent`/`failed`).

- **Removed the five unauthenticated global ingest endpoints and the
  three fixed robot routes** (v0.3 breaking):
  `POST /api/ingest/{alertmanager,pagerduty,simple,grafana}`, the
  root-level Bark catch-all route, and
  `/api/ingest/{feishu,wecom,dingtalk}-bot/{token}` (the #86 compat
  entries, superseded by the hook's feishu/wecom/dingtalk protocols) are
  gone — repoint senders at `/hook/{token}` (payload and response shapes
  are unchanged; enable the matching protocol on that token; DingTalk
  sign-mode senders keep the trailing `?` so appended sign params land in
  the query). The `config.yaml` switches
  `ingest.{alertmanager,pagerduty,simple,grafana,bark_compat}` no longer
  exist (unknown yaml keys are ignored without error); the settings ingest
  section carries only the mqtt/token counts now. Bark path-form senders
  move from `http://<bell>/<key>/...` to `http://<bell>/hook/<token>/...`
  (the key becomes the ingest token; the credential no longer leaks into
  event tags). Existing tokens are backfilled to the full protocol set by
  migration 014, so upgraded installs keep working until each token's set
  is narrowed deliberately.

### Added

- **Per-channel AI rewrite styles** (#68): `ai.rewrite.styles` — a list of
  {name, type, instructions} matched at delivery time by exact channel name
  (precedence) or channel type; the matched instructions are appended after
  the base hard rules (terse for SMS-like channels, verbose for Feishu,
  etc.). The Rewriter signature gains the channel identity; the settings AI
  card gains a style-override editor; the management API maps
  `rewrite.styles` end-to-end. Also documents that the tag-expression rule
  conditions (#68 item 1) shipped earlier via #31.

- **macOS tray variant** (#62): `-tags darwin_tray` + cgo builds carry the
  same tray menu as Windows/Linux (icon in the menu bar); darwin runs the
  systray loop on main.main (`SetupTray` split + `runtime.LockOSThread`)
  while the server lifecycle moves to a background goroutine. CI gains
  native macos build jobs — arm64 with a tray smoke test (startup /
  healthz / graceful SIGTERM exit 0), amd64 cross-arch build. The released
  darwin binaries stay CGO_ENABLED=0 headless until the owner flips the
  release matrix.
- **Recipient fields unified to dual semantics** (#72 follow-up): the 8
  remaining per-person fields (webhook url / bark key / ntfy topic /
  pushover user / telegram chat_id / twilio to / line to / sms_aliyun to)
  are optional at build time like smtp's `to` — subscription deliveries
  overlay the subscriber's value; a send that still lands empty fails with
  an explicit audit-visible error. sms_aliyun also gained its recipient-key
  registration so subscriptions can target it.
- **Community packaging recipes** (#64): Chocolatey package (nuspec +
  portable install/uninstall scripts) and a Nix flake (linux x86_64 /
  aarch64 pinned to v0.2.1 checksums; darwin entries templated until those
  release assets exist) complete the deploy/packaging/community set.
- **Plugin framework + spec** (#73): `internal/plugin` manifests (name /
  kind / own semver / `api_version` contract check refused on mismatch /
  secret fields) beside the factory registry, `internal/plugintest`
  conformance kit (build path, rate-limit sanity, success + 5xx/4xx as
  errors, credential-leak assertions), and the plugin development spec at
  docs/plugin-dev.md (zh/en). Explicit non-goal: out-of-process plugins /
  .so (breaks the single-binary CGO-free constraint).
- **Aliyun SMS channel** (`sms_aliyun`, the plugin pilot): Dysmsapi SendSms
  signed GET (HMAC-SHA1, pure Go, no SDK), `${content}` template variable
  filled with the rendered title+body (500-char cap, recovery prefix),
  per-phone sends, errors pass through only the API Code/Message;
  conformance-tested with an independent server-side signature
  recomputation.
- **SMTP mailbox pool** (#72): `accounts_json` carries N sender mailboxes in
  one channel — round-robin selection, per-mailbox calendar quotas
  (`limits.hour/day/month`, store-backed so restarts don't reset them), a
  per-mailbox batch min-interval, and a pool-wide per-recipient hourly cap;
  failed sends refund their quota reserve. The legacy single-mailbox config
  is unchanged.
- **Email ingest** (#72): an IMAP mailbox polled for alert mails from
  designated senders (`from_allowlist`) to designated recipients
  (`to_match`); subject → title (RFC 2047 + GBK decoding, optional severity
  prefixes), body → text (plain preferred, HTML stripped), Message-ID as
  dedup key. Config `ingest.email`.
- **Windows service wrapper** (#63): `mibee-bell service install|uninstall|start|stop`
  registers an auto-start service (config default `%ProgramData%\mibee-bell`),
  with crash auto-restart and Application event-log lifecycle entries;
  uninstall never touches data. `service run` is the SCM-internal entry.
- **Desktop tray icon** (#62): Windows interactive and Linux desktop sessions
  get a tray menu — open web UI / open data folder / version / graceful quit
  (quit cancels the serve context, same shutdown cascade as Ctrl+C).
  `-no-tray` disables it; darwin CGO-free builds ship without a tray.

### Changed

- Channel picker no longer offers the reserved `scout` ecosystem channel; the
  backend keeps it registered so existing configurations keep working.
- Documentation and marketing copy no longer reference a mobile app — the
  project has no app plan. Mobile delivery is covered by Bark / ntfy / Pushover.
- README positioning tightened to "lightweight self-hosted alert hub"; the
  competitor table and the Opsgenie end-of-service date are corrected.
- `install.sh` downloads from the project's own releases by default.
- Repository hygiene: build/agent-specific paths and `node_modules` caches are
  no longer tracked; example addresses in docs/tests use documentation ranges.

### Added

- `SECURITY.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, this changelog, and
  issue/PR templates.

## [0.2.0] — 2026-11-11

### Added

- **Per-person subscriptions**: a subscription layer after the gates — rules
  decide *whether* to alert, subscriptions decide *who, where, when* receives
  it. Quiet hours (crossing midnight) with deferred summaries, `critical`
  pass-through, recovery pairing, per-person views, and per-subscriber
  destinations with independent health.
- **Escalation to a person**: `escalate_to` accepts `@subscription`, calling
  that person on their own destination and bypassing quiet hours.
- **Federation M0/M1**: `bell-forward` channel pushes already-notified events
  to an aggregator (zero changes on the aggregator side); members accept
  cross-site silence pushes (TLS + origin allow-list + duration cap, default
  off) and the aggregator shows a per-site overview card.
- **Ecosystem discovery**: mDNS `_mibee-bell._tcp` (hand-written RFC 6762
  responder) and `/.well-known/mibee-service` with a stable device id.
- **PWA M0**: manifest, no-cache service worker, in-page browser notifications
  and notification deep links.
- **AI annotation extensions**: text rewrite, root-cause correlation,
  natural-language history query, and detection-bridge presets.
- Per-source heartbeat (dead man's switch), scheduled daily digest, and
  scheduled channel health checks were completed in this cycle.

### Added

- Authoritative DB-backed summary endpoints: `GET /api/v1/overview`,
  `GET /api/v1/flow/stats`, and `POST /api/v1/notifications/read-all`,
  so the web UI's stat cards, unread badge, and data-flow graph count the
  full retained tables instead of a truncated browser page.

### Fixed

- Data-flow graph Sources tier now aligns with `Settings → Ingest & tokens`
  on the History, Rules, and Channels pages: it is seeded from configured
  ingest tokens, never pruned per page, and explicitly marks unconfigured
  historical/selector-only sources. Node and edge counts come from full
  retained-notification aggregates; folded aggregate nodes no longer drop
  live SSE increments.
- "Mark all read" now marks every unread row server-side, and active silence
  counts expire on the clock tick instead of lingering until reload.

- Cooldown no longer swallows "recovered, then failed again"; re-opened alerts
  are deferred to the end of the window and delivered.
- Recovery notifications are a complete path: rendered as `✅ resolved`,
  carry `dedup_key`, close PagerDuty/Opsgenie incidents, follow the alert's
  escalation targets, and are excluded from alert/critical counts.
- Retention no longer gets stuck on foreign-key children.
- `GET` requests without a password hash no longer dead-lock first-run setup.

## [0.1.2] — 2026-11-04

### Added

- Release surface: three-architecture container images, checksum-verifying
  `install.sh`, fnOS packages for arm64/amd64, bilingual documentation set.
- Setup wizard, setup-password page, and an end-to-end self-check.

## [0.1.1] — 2026-11-04

### Added

- Automated release pipeline (tag → lint/test/coverage → cross-platform
  binaries → fnOS packages → published release assets).

## [0.1.0] — 2026-11-04

### Added

- First release: seven ingest endpoints (generic webhook, Alertmanager,
  PagerDuty Events v2, Grafana, simple JSON, Bark-compatible route, MQTT);
  dedup / cooldown / silence / escalation pipeline; L0 algorithms; SQLite
  history + SSE + embedded Web UI; eight channels (WeCom, DingTalk, Feishu,
  SMTP, Telegram, Slack, Discord, generic webhook); single static binary.
