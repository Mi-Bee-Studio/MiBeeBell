# HTTP / SSE API contract (v0.1)

[中文](../api.md) | **English**

> Conventions: except for the ingest endpoints and admin login, every `/api/v1/*` route requires `Authorization: Bearer <JWT>`.
> Error responses are uniformly `{"error":{"code":"...","message":"..."}}`; timestamps are unix ms; pagination is `?limit=` (the `before=` cursor is not implemented — lists return the most recent N entries in reverse chronological order).

## 1. Ingest endpoints (no JWT, token-based)

| Method | Path | Notes |
|---|---|---|
| ~~POST /api/ingest/webhook/{token}~~ (removed in v0.3; repoint at `/hook/{token}`) | — | MiBee envelope field semantics (dedup_key override, snapshot_url passthrough) are unchanged — see [ingest-guide.md](ingest-guide.md) |
| GET/POST/PUT | `/hook/{token}`<br>`/hook/{token}/{title}/{body}` | **Universal smart ingest entry**: one URL for every protocol — the payload shape is feature-detected and routed to the matching decoder (cascade: Bell envelope → PagerDuty `routing_key` → Feishu `msg_type` → WeCom/DingTalk `msgtype` → `alerts[]` (Grafana-superset fields = Grafana, else Alertmanager) → Bark `device_key`/path form → ntfy `topic`/Gotify `message`), and **the response is written in the detected protocol's own envelope** (Feishu `{code,msg}`, WeCom/DingTalk `{errcode,errmsg}`, PD `{"status":"success","dedup_key"}`, Bark `{code:200}`, everything else 202 `{"event_id"}`). **Gated by the token's per-credential protocol set** (migration 014, see §2.3): a disabled protocol is rejected in that protocol's own envelope (`protocol_disabled`). The byte-identical WeCom/DingTalk minimal-text case resolves via the token's enabled set (only one enabled = that one; both = WeCom default, tagged `compat.ambiguous`); `at`/`link`/`actionCard`/`feedCard` = DingTalk, `news`/`template_card` = WeCom. The Bark path form (GET/POST `/hook/{token}/{title}/{body}`, query params sound/group/level unchanged) keeps existing Bark scripts working — swap `api.day.app` for `http://<bell>/hook`; ntfy header mode (plain-text body + `X-Title`/`X-Priority`/`X-Tags`/`X-Topic`) is accepted too. The five old unauthenticated global endpoints (`/api/ingest/{alertmanager,pagerduty,simple,grafana}`, root Bark) and the three fixed robot routes (`/api/ingest/{feishu,wecom,dingtalk}-bot/{token}`, #86) are all **removed** — repoint at this entry (v0.3 breaking); DingTalk sign-mode senders swap the robot webhook for `/hook/{token}?` (**keep the trailing `?`** so the appended `&timestamp=…&sign=…` lands in the query and gets verified) |
| POST | `/api/ingest/heartbeat/{token}` | **Source heartbeat (dead man's switch, migration 005)**: empty body; token authentication same as the webhook. Once a token sets `heartbeat_timeout_s > 0`, the source must beat periodically within that window; on timeout the watchdog generates one `heartbeat.timeout` (error severity, `source` = the token's bound source, dedup key `<source>/heartbeat.timeout`) that goes through the normal pipeline, and a returning heartbeat auto-pairs a resolved. **No alert before the first beat** (no baseline). Response `{"status":"ok","source":"...","timeout_s":300,"recovered":false}`; unknown token 404, over-frequency 429 |
| GET | `/healthz` | Liveness + version |

> `server.base_url` is currently a reserved key (not used in snapshot/deep-link assembly); setting it has no side effects.

Response semantics: a successful ingest means the event has entered the bus (`202 {"event_id":"..."}`); it does **not** mean it has been notified (notification outcomes are in notifications/deliveries) — ingest and dispatch are asynchronous, and the API never 5xx's because of a channel failure.

## 2. Admin endpoints

| Method | Path | Notes |
|---|---|---|
| POST | `/api/v1/auth/login` | `{"password":"..."}` → `{"token":JWT,"stream_token":"..."}` (single-admin admin, same model as the rest of the ecosystem) |
| GET | `/api/v1/events` | `?since=&until=&source=&type=&severity=&dedup_key=&limit=` |
| GET | `/api/v1/events/{id}` | Single event (includes type/tags — the notification object does not carry these two fields; "Create rule from this" / "Silence this kind" fetches the real event type from it) |
| GET | `/api/v1/notifications` | `?since=&severity=&unread=1&limit=` (invalid `severity` → 400); includes an aggregated delivery-status summary; `?subscription_id=N` filters per person (the notifications that subscriber's ledger mentions — delivered, held and dropped alike, newest first) |
| GET | `/api/v1/deliveries?notification_id=` | Delivery audit detail |
| GET | `/api/v1/deliveries/stats?hours=N` | Per-channel delivery counts `{"stats":[{"Channel","Sent","Failed","Skipped"}]}` (default 24h, cap 30d; delivery-audit rollup) |
| GET | `/api/v1/overview?day_start_ms=N` | Authoritative full-table counters (today / unread / critical today / active silences incl. cron windows / ingest tokens & sources / rules / channels); `day_start_ms` is the client-local midnight in unix ms, invalid or negative answers 400, omitted = 0 disables the "today" boundary |
| GET | `/api/v1/flow/stats` | Full-retained notification traffic aggregates `{"sources":{},"rules":{},"edges":[{"source","rule_id","count"}],"pruned_sources":N}` feeding the data-flow graph. Sources with no traffic in the last **7 days** (default) are folded server-side into `pruned_sources`; `?window_days=0` disables the fold |
| GET/POST/PUT/DELETE | `/api/v1/rules[/{id}]` | Rule CRUD (`match` includes the optional `expr` condition expression; syntax in [pipeline.md](pipeline.md) §1.1; validated on save, invalid → 400) |
| POST | `/api/v1/rules/preview` | Rule match preview (dry run, see §2.8) |
| GET/POST/PUT/DELETE | `/api/v1/channels[/{id}]` | Channel CRUD; credentials masked `***` in responses. `Mode` = `broadcast` (default; recipient fields required; usable by rules/escalations/digest/health checks) or `template` (per-person subscription template only; recipient fields optional; rejected by rules/escalations/digest, skipped by health checks); `/channels/{name}/test` answers 400 `template_channel` for templates |
| POST | `/api/v1/channels/{name}/test` | Sends a test notification (title `🧪【信息】MiBeeBell 测试通知`; body names the channel/type and the current time) |
| POST | `/api/v1/channels/qr/start` | Start a channel QR onboarding session: `{"type":"clawbot|qqbot","channel_id"?:N,"name"?:string}` (creating needs `name`; updating needs `channel_id` of the same type) → `{session_id,type,status,message?,qr_image?,qr_text?,expires_at?,channel_id?,channel_name?}`; `qr_image` is a PNG data URL and credentials are never returned |
| GET | `/api/v1/channels/qr/{session_id}` | QR session snapshot (same shape); `status` ∈ `wait\|scaned\|need_verifycode\|confirmed\|expired\|blocked\|error\|cancelled`; `confirmed` carries only `channel_id`/`channel_name` |
| POST | `/api/v1/channels/qr/{session_id}/verify` | Submit the phone verification code `{"code":"..."}` → `{"status":"ok"}` (only while `need_verifycode`; otherwise 400; blank code 400) |
| DELETE | `/api/v1/channels/qr/{session_id}` | Cancel a QR session (idempotent) → `{"status":"cancelled"}`; a `confirmed` session is left unchanged |

QR onboarding (`clawbot` / `qqbot`): after `start` the server drives the official QR protocol in the background (WeChat iLink or the QQ open-platform bind task); the web UI polls the snapshot and calls `verify` while `need_verifycode`; on `confirmed` the credentials are saved automatically (new channels are enabled in `broadcast` mode; with `channel_id` the other config fields are kept and the new credentials merged) and the dispatcher reloads.
| GET/POST/DELETE | `/api/v1/silences[/{id}]` | Silence windows; POST scopes with `match` (`duration` may set the window length too), or `{"global":true,"duration":"1h"}` for an **explicit global silence** (empty match; the old `dedup_key` parameter is removed and answers 400 `dedup_key_removed`); `{"cron":"23:00-06:00"}` makes a daily window (wraps midnight); a federation aggregator may add `"federate":true` |
| GET/POST/PUT/DELETE | `/api/v1/subscriptions[/{id}]` | Per-person subscription CRUD (P2 layer, §2.9): each notification also fans out per person beyond the rule's channels — person x selector x channel recipient overrides x quiet hours |
| POST | `/api/v1/events/{id}/feedback` | `{"action":"confirm|false_positive|ack"}` (implemented in M8: event → latest-notification resolution, actor optional) |
| POST | `/api/v1/subscriptions/{id}/test` | Send a test to this subscriber's own address (synchronous, bypasses quiet hours) |
| GET/PUT | `/api/v1/settings/ai` | AI settings read/write (see §2.1); persisted back into the `ai:`/`enrich:` sections of bell.yaml, effective after restart |
| GET | `/api/v1/auth/session` | Session probe: `{"via":"jwt"}`, or via the gateway `{"via":"gateway","username":...,"admin":...}` |
| GET | `/api/v1/auth/stream-token` | Refresh the SSE short-lived ticket |
| GET | `/api/v1/mesh` | Mesh cluster view (`{"enabled":false}` when not enabled) |
| GET | `/api/v1/federation/sites` | Federation member-site overview: registry + last silence-push outcome + per-`bell-<site>`-source forwarding liveness (federation M1) |
| POST | `/api/ingest/federation/silence` | **Member accept surface** (token-authed; 404 while `federation.accept` is off): silences pushed by the aggregator. Accept policy = enabled+token+origin allow-list+duration cap (default 24h; cron recurring windows are rejected unless `federation.accept.allow_recurring: true`); `starts_at: 0` defaults to now; pushed rows land as `CreatedBy=federation/<origin>`, and deletes (by id or content) may only retract rows of the same origin (cross-origin 403) (federation M1) |
| GET | `/metrics` | Prometheus (no JWT, intranet-facing listener) |

### 2.1 AI settings (GET/PUT `/api/v1/settings/ai`)

Request and response share one snake_case shape (matching `config.ai`):

```json
{
  "ai": {
    "daily_budget": 100,
    "cache_ttl_seconds": 600,
    "breaker_failure_threshold": 3,
    "breaker_cooldown_seconds": 60,
    "decision": {
      "enabled": true, "embedded": true,
      "name": "", "base_url": "", "model": "",
      "timeout_seconds": 0, "instructions": "", "criteria": {},
      "downgrade_choices": [], "min_confidence": 0.7
    },
    "rewrite": { "enabled": false, "instructions": "", "styles": [] },
    "providers": [ { "name": "...", "base_url": "...", "api_key": "***", "model": "...", "lang": "", "timeout_seconds": 0 } ]
  },
  "enrich": [ { "name": "...", "url": "...", "headers": {"Authorization": "***"}, "timeout_seconds": 10, "stage": "pre_dispatch" } ]
}
```

- `decision.embedded: true` = the embedded System One student model (compiled into the binary, default triage question only — `instructions`/`criteria`/`downgrade_choices` must be empty or 400); false/absent uses the remote `base_url` form. See [decision-model.md](decision-model.md).
- Credential fields (`providers[].api_key`, `enrich[].headers`) always read back as `***`; echoing `***` on PUT keeps the stored value (keep-if-masked).
- Validation failure 400 `{"error":{"code":"invalid"}}`; persisted success 200 with the read shape.
- v0.3 removed `ai.gates` (ADR-036): unknown fields are ignored and `GET` no longer returns a `gates` section.

### 2.2 AI runtime status (GET `/api/v1/ai/status`)

ADR-032's "discoverable" face: the live health of every mounted analyzer plus tier-2 budget counters (`analyzers` is an empty array when no AI is mounted).

```json
{
  "degraded": false, "breaker_open": false,
  "daily_budget": 100, "tier2_used_today": 12,
  "analyzers": [
    { "name": "decision/embedded", "tier": 1, "state": "ok",
      "consecutive_errors": 0, "breaker_opens": 0 },
    { "name": "openai_compat/openrouter", "tier": 2, "state": "breaker_open",
      "consecutive_errors": 3, "last_reason": "timeout",
      "last_error": "openai_compat/openrouter: context deadline exceeded",
      "last_error_at": "2026-10-31T12:00:00Z", "last_ok_at": "2026-10-31T11:40:00Z",
      "breaker_opens": 1 }
  ]
}
```

`state` ∈ `ok` | `degraded` (failures seen but the breaker is not open) | `half_open` (probing) | `breaker_open`. **Mounted-but-never-called analyzers are listed from startup too** (an `ok` row with zero stats) — the health card does not wait for the first event to appear.
Notification objects (`GET /api/v1/notifications` entries) gained `AIStatus` (degradation annotation; empty = healthy) and `TraceID` (OTel pipeline trace, see [observability.md](observability.md)).

### 2.2.2 Natural-language query (POST `/api/v1/ai/query`, ai-roadmap nl-query)

`{"q":"昨天的严重告警"}` (e.g. "yesterday's critical alerts") → the tier-2 LLM translates the question into a structured filter and runs it over the last 400 notifications (**the model sees only the question and the source vocabulary, never alert content**):

```json
{ "filter": { "since_hours": 24, "severity": "critical", "source": "mibee-nvr" },
  "total": 3, "notifications": [ …up to 50… ] }
```

Every filter item is clamped (time window ≤720h, severity whitelist, keywords ≤80 characters). No L2 provider → `503 no_l2`; translation failure → `502 ai_failed`. UI entry: the "AI" button in the Notification Center toolbar.

### 2.2.3 Root-cause correlation (GET `/api/v1/ai/correlate?hours=24`, ai-roadmap correlate)

Recent notifications are clustered into "event clusters" by time proximity plus source/reference relations; each cluster returns counts/top severity/sources/title digest/time window and a one-line cause (AI-annotated when an L2 is configured, an algorithmic summary otherwise). Read-only analysis; no data is modified. UI entry: the "Root-cause correlation" icon in the Notification Center toolbar.

### 2.2.4 AI text rewrite (`ai.rewrite`, off by default, ai-roadmap rewrite)

Once enabled under Settings → AI → "AI text rewrite", an LLM rewrites the title/body into a concise, actionable version before delivery: **text only** — severity/snapshot/ID are untouched; the original notification stays in history forever; AI failure falls back to the template text automatically (observable via `bell_ai_rewrite_total{result=error}`). Style instructions are configurable (empty = the built-in default: keep the original language, never invent facts).

### 2.2.5 Vision bridge preset (ai-roadmap vision-bridge)

Settings → AI → HTTP tagging services → "New from preset → MiBeeNvr AI detection tagger": prefills per the tagging contract in [vision.md](integrations/vision.md) (URL/credentials filled in per instance; the preset carries no host addresses). Any HTTP service implementing that contract can inject detection-result tags into notifications.

### 2.2.1 Security behavior of the general webhook ingest

- Per-token **rate limiting**: token bucket, burst 120, sustained 5/s (≈300/min) — over the limit `429 {"error":{"code":"rate_limited"}}` + `Retry-After: 1`; legitimate re-scan storms stay far below this
- Unknown token `404`; both count into the metric `bell_ingest_rejected_total{reason=unknown_token|rate_limited}` (the discovery signal for leaks/abuse)
- On the trace side `url.path` is always redacted to `/hook/***` (the token never enters any span)
- Leak response: delete the token on the settings page (**instant revocation, no restart**) → create a new token and fill it back into the sender

### 2.3 Ingest tokens (`/api/v1/ingest-tokens`, ADR-034)

Webhook credentials for external systems to push with — managed via Web/DB, **add/remove takes effect immediately (no restart)**. `config.yaml ingest.webhook_tokens` is only seeded on the first startup when the table is empty.

- `GET /api/v1/ingest-tokens` → `{"tokens":[{"id":1,"name":"mibee","token":"***x4f","default_source":"mibee","protocols":["webhook"],"heartbeat":{"timeout_s":300,"state":"ok","last_beat_ms":0,"alerted_at_ms":0}}]}` (the token is always masked, only the last 4 characters visible; `protocols` = the protocols the universal hook entry accepts for this credential, an empty array = a pre-migration legacy token = every protocol)
A **built-in default token is seeded automatically on first boot** (name/default_source both `mibee`, protocols `["webhook"]` only — dedicated to the MiBee internal envelope); `config.yaml ingest.webhook_tokens` seeds only while the table is empty on first boot; a meta flag guarantees the built-in token seeds exactly once and never resurrects after deletion.

- `POST` `{"name":"...","default_source":"mibee-nvr","protocols":["webhook","grafana"],"token":"","heartbeat_timeout_s":0}` → 201 returns the **full token (only this once)**; empty `protocols` = `["webhook"]`; unknown keys dropped, de-duplicated; empty token = a secure random `bell-`-prefixed value is generated; duplicate value 409; `heartbeat_timeout_s` 0..604800 (0 = not monitored, cap 7 days)
- `PUT /{id}` `{"name":"...","default_source":"...","protocols":[...],"heartbeat_timeout_s":...}` → changes metadata / protocol set / heartbeat timeout (the token value cannot be changed; rotation = delete and recreate; `protocols` omitted = keep the stored set)
- `POST /{id}/reveal` → `{"token":"bell-..."}` the full token (JWT-gated; for rows with no create moment left, in practice the seeded default mibee token)
- `DELETE /{id}` → deletes and immediately removes it from the ingest hot path (requests with that token 404 on the spot; the heartbeat status row goes with it)

### 2.4 Observability (GET/PUT `/api/v1/settings/telemetry`)

The `otel:` section (ADR-033). Header values are masked `***` on read; sending `***` back on PUT = keep the stored value. Takes effect **after restart** once saved.

```json
{"enabled":true,"endpoint":"otel-collector:4317","protocol":"grpc","insecure":true,
 "headers":{"authorization":"***"},"sample_ratio":1}
```

### 2.5 Ingest settings (GET/PUT `/api/v1/settings/ingest`)

`{"mqtt_brokers":N,"webhook_tokens":N}` counts (the lists themselves are managed by the token page/yaml respectively, and are carried over faithfully from disk on rewrite). The five v0.2.x compat-route switches (`alertmanager`/`pagerduty`/`simple`/`grafana`/`bark_compat`) were **removed together with the unauthenticated endpoints** (v0.3 breaking; old yaml keys are ignored); enabling compat protocols is now per token via its `protocols` set (§2.3). Takes effect **after restart** once saved.

### 2.6 Rendering / retention (GET/PUT `/api/v1/settings/render`, `/api/v1/settings/retention`)

render: `default_lang` (zh-CN|en-US) + `timezone`. retention: `events`/`notifications`/`deliveries` ("30d" style, "0" = forever, empty = the defaults 30d/90d/30d). Takes effect **after restart** once saved.

### 2.7 Admin password: first-run setup and change

**First-time setup** (fresh install, while `auth.password_hash` is empty):

- `GET /api/v1/auth/setup-status` (no auth) → `{"needs_setup":true}` — the login page shows the first-run password form instead of the login wall based on this
- `POST /api/v1/auth/setup` (no auth, **accepted only while no hash exists**) `{"password":"... (≥8 chars)"}` → bcrypt persisted to config.yaml and immediately returns `{"token","stream_token"}` (same contract as login — you go straight in after setting it); an already-configured instance returns 403 `already_configured` and must go through login + password change
- While no hash is configured, `login` returns 403 `setup_required` (semantic, no longer the vague bad_credentials)

**Everyday change** (POST `/api/v1/auth/password`, hot-effective):

`{"current_password":"...","new_password":"... (≥8 chars)"}` → verify the current password → new bcrypt persisted → **the JWT signing key rotates hot and every existing session is invalidated immediately** (response `relogin_required:true`); log in again with the new password.

> CLI alternative: `mibee-bell hash-password` reads stdin (or `-password`) and prints a bcrypt hash to fill into `auth.password_hash` by hand — suited to initialization scenarios where the Web UI is unreachable.
>
> Login rate limiting: 5 consecutive failures from one client lock it out for 15 minutes (while locked out, the correct password is rejected too) — `password grant`-style clients must **not auto-retry** on failure.

### 2.8 Rule match preview (POST `/api/v1/rules/preview`)

Dry-runs a selector against recent events (read-only; no notifications sent). The live previews in the rule editor and the silence form are this very endpoint:

```json
{ "match": { "expr": "zone = lab" }, "priority": 40, "rule_id": 1, "limit": 500 }
```

- `match`: the same `match` selector as rules/silences (required; invalid expression → 400 `bad_expr`, see below);
- `priority`: only when provided is the priority simulation run (`ranked:true`) — a rehearsal of how many events this rule would "take over" under the Pick order and how many would be taken by higher-precedence rules; omit it for a plain selector count (the silence case);
- `rule_id`: excludes itself when editing an existing rule (otherwise it competes with itself);
- `limit`: scan the most recent N events (default 500, cap 2000); resolve events are skipped.

Response essentials: `scanned` / `matched`; when ranked also `wins` / `unrouted` (previously matched no rule) / `taken_from` (which rules it takes over from, counted per rule) / `shadowed` / `shadowed_by`; `samples` up to 10 entries (including `current` — which rule the event goes to without this rule).

**Selector validation errors** (same shape for rule/silence saves and preview):

```json
{ "error": { "code": "bad_expr", "expr_code": "unclosed_paren", "pos": 8, "detail": "(", "message": "expr: unclosed_paren at 8: (" } }
```

`expr_code` ∈ `unexpected_token|unterminated_string|expected_operator|expected_value|unclosed_paren|empty_list|unknown_severity|bad_regex|bad_number|too_long|too_deep`; `pos` is the 0-based **character** offset (CJK/emoji count as one character, so the UI can place the cursor easily). An invalid `severity_gte` value yields `bad_match` (no expr_* fields).

### 2.9 Per-person subscriptions (`/api/v1/subscriptions`, P2 layer M0)

A subscription answers "who hears it, where and when": rules keep deciding whether an event alerts,
the gates (dedup/cooldown/silence) are not re-run per person; each subscription delivers matching
notifications to "an existing channel + that person's recipient-field overrides".

```json
{
  "Name": "Alex night shift",
  "Match": {"source": "mibee-nvr", "severity_gte": "warning", "expr": "zone = lab"},
  "Channel": "ntfy-ops",
  "Overrides": {"topic": "alex-night"},
  "QuietHours": "23:00-07:00",
  "CriticalBypass": true,
  "QuietDigest": true,
  "NotifyResolved": true,
  "Enabled": true
}
```

- **Destination**: `Channel` references an existing channel (its server/credentials/proxy carry over);
  `Overrides` accepts only that channel type's **recipient fields** (ntfy `topic`, bark `key`, smtp `to`,
  telegram `chat_id`, webhook `url`, ... — `GET /subscriptions` returns the full `recipient_keys` table);
  overriding `server`/`api_base` and friends is a 400. Credential overrides read back masked as `***`;
  sending the mask through unchanged keeps the stored value.
- **Quiet hours** (render timezone, midnight wrapping): `critical` is delivered at once by default
  (`CriticalBypass`); `error` waits for the **summary sent when the window ends** — never dropped;
  `warning`/`info` are held for that summary (turn `QuietDigest` off to drop them instead). A failed
  summary retries next sweep; a disabled/deleted subscription discards what it holds.
- **Recoveries**: whoever got an alarm gets its recovery (paired by dedup_key, even when the recovery
  payload lost its tags); inside quiet hours a recovery travels with the urgency of the alarm it closes.
- **Audit**: `deliveries` rows carry `SubscriptionID` (0 = the rule's channel delivery); fan-out decisions
  are recorded in the `notification_recipients` ledger; metrics `bell_subscription_fanout_total{outcome}`
  and `bell_subscription_quiet_summaries_total{result}`.
- Validation on save: name required and unique (<=64 chars), channel must exist, selector and
  `QuietHours` format legal; a bad expression -> 400 `bad_expr`.
- **Escalation chains can page a person**: a rule's `escalate_to` entry may be `@subscription-name` —
  when the escalation fires, that person is paged at their own destination (**quiet hours bypassed**:
  an escalation is the loud path; a @entry naming a missing subscription is skipped with a warning log).

## 3. SSE stream

```
GET /api/stream?token=<stream_token>&since=<unix-ms>
```

- `stream_token`: returned by login, valid 5 minutes, refreshable via `POST /api/v1/auth/stream-token` (EventSource cannot carry headers and rotating the main JWT is impractical, hence a separate short-lived ticket).
- Event types (the SSE `event:` field):
  - `notification` — a new notification (with title/body/severity/snapshot_url; any client consumes the same stream)me stream)
  - `delivery` — delivery status change (channel ok/degraded)
  - `silence` / `escalation` — window takes effect / escalation triggered (live UI badges)
- Reconnection: the client sends the `Last-Event-ID` **request header** (the server resumes from the notification id); the server keeps an in-memory ring buffer of the last 512 entries. The `since=` query parameter is not implemented.
- Comment lines on the stream (starting with `:`, auto-ignored by EventSource): one `: connected` line is written the moment the connection is established (so reverse proxies that buffer until the first payload byte — e.g. the NAS desktop gateway — release the response headers immediately, and the client need not wait for the first heartbeat to become "live"); afterwards one `: ping` line every 15 seconds as a keepalive.

## 3.1 Notification object (full sample)

`GET /api/v1/notifications` entries and the SSE `notification` event are isomorphic (the same struct serialized):

```json
{
  "ID": "d7e00e14-4e09-430e-a928-fd04c51a2788",
  "EventID": "7fa7f6ed-bee6-4a18-912e-d07b615ef6ae",
  "RuleID": 1,
  "Severity": "warning",
  "Title": "服务器 CPU 温度过高",
  "Body": "CPU 82°C 超过阈值 75°C，持续 5 分钟",
  "Lang": "zh-CN",
  "Escalated": false,
  "CreatedAt": "2026-11-04T19:45:48.602+08:00",
  "SnapshotURL": "http://192.0.2.10/snap/cam-01.jpg?api_key=...",
  "Source": "server-monitor",
  "SourceRef": "nvr-host",
  "ReadAt": null,
  "Resolved": false,
  "AIStatus": "",
  "TraceID": "4bf92f3577b34da6a3ce929d0e0e4736"
}
```

(The Chinese sample strings read: Title — "Server CPU temperature too high"; Body — "CPU 82°C has exceeded the 75°C threshold for 5 minutes".)

- `ReadAt`: `null` = unread (a timestamp lands once marked via `POST /api/v1/notifications/{id}/read`; clients' unread lists filter on exactly this);filters on exactly this);
- `Resolved`: `true` = a recovery notification (its event carries `resolved_at`). `Severity` stays at the original alert's level (it says "what recovered"); clients should render it in the recovery style and keep it out of alert/critical counts; the SSE `notification` event carries the field too. Migration 008 backfilled pre-upgrade historical recovery notifications to `true`;
- `AIStatus`: AI degradation annotation, **empty string = healthy** (non-empty means the AI layer was breaker-open/degraded when this notification was emitted, so the summary is missing);
- `TraceID`: the OTel pipeline trace (empty when telemetry is off); matches the log trace_id, for end-to-end debugging.

## 4. Notification center API (client pull, implemented in M8)

- `GET /api/v1/notifications?since=&unread=1` paginated pull: `unread=1` returns unread only; rows carry `SnapshotURL`/`Source`/`SourceRef` (stability-promised fields) and `ReadAt` (null = unread).
- `POST /api/v1/notifications/{id}/read` marks read (idempotent; unknown id 404).
- `POST /api/v1/notifications/read-all` marks every unread notification read and returns `{"status":"read","count":N}` (keeps the "mark all read" action consistent with the full-table unread counter).
- The SSE `notification` event (§3) matches the row fields above (the same struct serialized).
- Deep links (tap to jump into the event source / playback) are defined by the client; Bell only guarantees that `snapshot_url` and the event source reference fields stay stable.

## 5. Ecosystem service discovery (LAN)

The MiBee ecosystem LAN-discovery contract: one scan
classifies every service type. Bell implements two of the three pieces (the
UDP broadcast path has no registered port yet — mDNS + the identity endpoint
suffice).

- `GET /.well-known/mibee-service` — **unauthenticated identity endpoint**
  (minimal disclosure, no sensitive fields):

  ```json
  {"service":"bell","name":"<instance name>","ver":"<build version>","id":"<stable device id>"}
  ```

  - `id` is a UUIDv4 generated on first boot and persisted (DB meta table);
    stable across restarts, upgrades and IP changes — the client-side binding
    anchor;
  - `name` = `server.device_name` (optional config), defaults to the hostname;
  - a subnet scan classifies by `service`; services without this endpoint
    fall back to the client's existing fingerprints.
- **mDNS**: announces `_mibee-bell._tcp` (TXT shaped exactly like the NVR's
  `_mibee-nvr._tcp`: `ver=1` / `id` / `name` (URL-encoded) / `tls=0|1` /
  `api=<HTTP port>`), so the client reuses its parser as-is.
  `server.discovery.mdns.enabled: false` turns it off (default on);
  announcement failures are logged and never block the service.
- `tls` mirrors whether `server.base_url` is https (Bell never terminates
  TLS itself; 1 behind an https reverse proxy).

## 6. Compatibility promises

- The ingest endpoints (§1) are treated as an **externally stable contract from v0.1**: fields are only ever added, never semantically changed.
- `/api/v1/*` may break during v0.x (only the Web UI and ecosystem tools consume it); frozen from v1.0 on.
