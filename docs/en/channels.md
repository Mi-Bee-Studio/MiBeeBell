# Channel adapter specification (v0.3 current state; historical design notes included)

[中文](../channels.md) | **English**

> Principle (design iron rule 3): **one channel, one file, one interface**. When a channel platform changes its policies, only the adapter dies.

> Web UI: the Channels page "New channel" type picker groups the 31 registered types into 7 categories, collapsed by default, expandable/collapsible per category or via "Expand all / Collapse all"; search auto-expands matching categories. The `clawbot` / `qqbot` forms support QR onboarding (see [User Guide §7.3](user-guide.md#73-channel-type-picker-foldable-categories-and-qr-onboarding)).

## 1. Plugin interface

```go
// internal/channel/channel.go
type Channel interface {
    Name() string                                   // the type identifier in config, e.g. "wecom_robot"
    Send(ctx context.Context, msg RenderedMessage) error  // a single delivery; retries are the dispatcher's uniform job, adapters never retry
    RateLimit() (burst int, window time.Duration)   // the channel's own rate-limit declaration (token-bucket parameters)
}

type Factory func(cfg map[string]string, r Renderer) (Channel, error)

// internal/channel/registry.go — self-registration in init()
func Register(typeName string, f Factory)
```

Constraints:

- Adapters are **forbidden** from starting their own goroutines, writing to the database, or touching other channels; they do one thing only: "rendered message → call to that platform's API".
- Each channel independently configures `proxy` / `timeout` (default 10s) — a China-based instance sends Telegram through a channel-level outbound proxy (survey §5.4).
- Credential fields (key/token/secret/webhook url) are encrypted by the store layer; adapters receive the decrypted configuration.
### 1.1 Channel modes: broadcast vs subscription template (v0.3, #111)

Same Channel interface, registry, adapters, credential encryption, proxy, rate limiting, health tracking, masking and subscription `Overrides`; from v0.3 every channel carries an explicit `mode` field (DB `channels.mode` / API `Mode`, values `broadcast` | `template`, default `broadcast`; existing rows are classified once during migration by whether a recipient field is present):

| Dimension | Broadcast channel `broadcast` | Subscription template `template` |
|---|---|---|
| Role | First layer: event → notification → shared group destination (Feishu/WeCom group, mail group, …) | Second layer: destination template for per-person subscriptions only |
| Recipient fields | **Required**, validated at creation (url/chat_id/topic/to/key…) | **May be empty**; each subscriber's `Overrides` supplies them |
| Rule `Channels` / `escalate_to` / digest / health checks | Allowed | **Forbidden** (400 `template_channel`; health checks skip it) |
| Channel test `/channels/{name}/test` | Sends a real test message | Not applicable (400 pointing to the subscription test) |
| Subscription `Overrides` | Optional override (personal copy alongside the broadcast) | Must cover the recipient fields (400 `recipient_required`; send-time `mustRecipient` still guards) |

The wizard only creates `broadcast` channels (recipient required, save-and-test); the Channels page can create `template` channels labelled "subscriptions only"; channel types without any recipient field (group robots, incident services) cannot be templates.

## 2. v0.1 channel list (8 channels, confirmed in decisions.md ADR-021)

| type | Channel | Rate-limit declaration (default) | Notes |
|---|---|---|---|
| `wecom_robot` | WeCom group robot | 18 / 60s | official 20/min, with safety margin |
| `dingtalk_robot` | DingTalk custom robot | 18 / 60s | signed (secret + timestamp) |
| `feishu_robot` | Feishu custom robot | 18 / 60s | signature verification supported (optional) |
| `smtp` | SMTP email | 6 / 60s | works across QQ/163/SES/Resend; body Markdown→HTML |
| `telegram` | Telegram Bot | 20 / 60s | per-channel proxy supported (socks5/http) |
| `slack` | Slack Incoming Webhook | 1 / 1s | |
| `discord` | Discord Webhook | 5 / 60s (official 50/min) | |
| `webhook` | Generic Webhook | 10 / 60s | JSON POST + optional HMAC-SHA256 signature header; shared by China and overseas instances |

## 2a. v0.2 channels (3 channels, landed 2026-10-29)

| type | Channel | Rate-limit declaration (default) | Notes |
|---|---|---|---|
| `bark` | Bark (iOS push) | 20 / 60s | JSON `/push`; `server` can be self-hosted; critical → timeSensitive level breaks through Focus (**recoveries never do**); success self-judged from the `code==200` envelope |
| `ntfy` | ntfy (ntfy.sh / self-hosted) | 12 / 60s | JSON publish against the root path; severity→priority (info/warning→3, error→4, critical→5) + tag mapping; **recoveries are always priority 3 + the `white_check_mark` tag**; `token` supports Bearer auth (protected topics / self-hosted auth) |
| `pushover` | Pushover | 60 / 60s | form-encoded `messages.json`; severity→priority (info→-1, warning→0, error→1, critical→2 emergency with retry=60/expire=3600); **recoveries are always priority 0 (never emergency)**; title 50 / message 1024 truncation |

All three support the `proxy` outbound proxy and self-hosted server overrides.

## 2b. v0.3 channels (5 channels, landed 2026-10-30 — every roadmap channel is now wired)

| type | Channel | Rate-limit declaration (default) | Notes |
|---|---|---|---|
| `wecom_app` | WeCom app message | 100 / 60s | a self-built app pushes members (including the WeChat plugin); access_token caching + one automatic-refresh retry on 40014/42001; `corpid`+`agentid`+`secret`, `to_user` defaults to `@all` (multiple people separated by vertical bars) |
| `twilio` | Twilio SMS | 30 / 60s | Basic auth + form-encoded `Messages.json`; E.164 numbers; **paid, recommended for `escalate_to` only** |
| `pagerduty` | PagerDuty Events v2 | 60 / 60s | `routing_key` travels in the request body; `dedup_key` passed through (the PD side correlates and dedupes automatically); severity passed straight through (PD's four levels share Bell's names); **recovery = `event_action: resolve` (closes the incident by the same dedup_key)**, a recovery with no dedup_key has nothing to correlate → not sent; **recommended for `escalate_to` only** |
| `opsgenie` | Opsgenie | 60 / 60s | `GenieKey` header; severity→P1 (critical)/P2 (error)/P3 (warning)/P4 (info); alerts are created with `alias` = dedup_key (repeat notifications for an unclosed alert are merged and counted on the Opsgenie side); **recovery = close by alias** (`POST /v2/alerts/{alias}/close?identifierType=alias`); **recommended for `escalate_to` only** |
| `line` | LINE Messaging API | 60 / 60s | Bearer-token text push (truncated at 5000 characters); `to` = user/group ID |

All five support the `proxy` outbound proxy and `api_base` overrides. With this, every v0.1–v0.3 roadmap channel (8+3+5 = 16 types) is wired; with the plugin channel `sms_aliyun` and `bell-forward` there are 18 registered types; the long tail is extended separately via nikoksr/notify fallback adapters (Send is delegated to the library, while retry/audit stay in our own hands; see survey §2.3). The v0.3.1 batch adds 13 more types (see 2d), for 31 registered types (plus the hidden legacy `scout` placeholder).

## 2c. Plugin-framework channels (#73, 2026-12-15)

| type | Channel | Rate-limit declaration | Notes |
|---|---|---|---|
| `sms_aliyun` | Aliyun SMS (plugin pilot) | 30 / 60s | Dysmsapi SendSms signed GET (HMAC-SHA1, pure Go, no SDK); template `${content}` variable = rendered title+body (500-char truncation, recoveries prefixed 【已恢复】); errors pass through only the API Code/Message; `api_base`/`proxy` supported. Built on the plugin manifest contract — see [plugin-dev spec](plugin-dev.md).

## 2d. v0.3.1 channel batch (13 channels, 2026-12-30)

| type | Channel | Rate-limit declaration | Notes |
|---|---|---|---|
| `qqbot` | QQ official bot | 20 / 60s | Open-platform Bot API v2 active messages (group group_openid / single-chat user openid — **not QQ numbers**); `app_id`+`secret` for the token (7200s cache; the token endpoint follows an `api_base` override); platform caps: 20 msgs/min and 1000/day per relationship; err_code 40034105 (active-message switch off) / 40054013 (user refused) / 40034101 (not a group member) / 40054004 (no friend relation) are permanent, never retried; URLs in the body must be registered in the console |
| `gotify` | Gotify | 60 / 60s | Self-hosted push; severity→priority: info 3 / warning 5 / error 7 / critical 9, **recoveries fixed at 3**; `token` is per-person (the bark-key pattern) |
| `home_assistant` | Home Assistant | 30 / 60s | `POST /api/services/<service>` with a long-lived Bearer token; `service` is per-person (each subscriber's own notify target); payload carries severity/dedup_key/resolved — pairs naturally with voice, screens and lights |
| `mqtt_out` | MQTT outbound | 30 / 60s | One-shot connect→publish→disconnect (honors the "adapters keep no long-lived connections" contract); severity→QoS (info 0, everything else 1); optional `retain`; `topic` is per-person; payload mirrors the webhook channel |
| `matrix` | Matrix | 30 / 60s | `PUT m.room.message` with txnId = event_id idempotency (the server deduplicates retries); `room_id` is per-person |
| `dingtalk_app` | DingTalk app message | 60 / 60s | Cached gettoken + asyncsend_v2 (agent_id + userid_list); `to_user` is per-person; errcode 60103/40014/42001 refresh-and-retry once |
| `feishu_app` | Feishu app message | 60 / 60s | Cached tenant_access_token + im/v1 text; `receive_id` is per-person (open_id/user_id/union_id/email); code 9999166x refresh-and-retry once |
| `apprise_api` | Apprise bridge | 30 / 60s | The operator runs caronc/apprise-api; Bell stays single-binary and dependency-free; `POST /notify/{key}`; type maps to info/success/warning/failure; `key` is per-person |
| `sms_tencent` | Tencent Cloud SMS | 30 / 60s | TC3-HMAC-SHA256 signing (pure stdlib, no SDK); the template's first param = rendered title+body (500-char truncation, recoveries prefixed); Limit/TryAgain codes stay retryable, everything else permanent; **paid — pair with `daily_budget_events`** |
| `wechat_mp` | WeChat mini-program subscribe message | 30 / 60s | The official WeChat path for personal mini-programs; **one authorization = one message** (accounted per openid×template_id) — pair with critical low-frequency rules and `daily_budget_events`; `data` is a required JSON template map with `${title}/${body}/${content}/${severity}/${time}` placeholders; 43101 (user refused) is permanent; the mini program must offer a subscribe entry and collect openids |
| `twilio_voice` | Twilio voice call | 10 / 60s | TwiML `<Say>` speaks title + body (zh→zh-CN); **paid — escalation chains only, pair with `daily_budget_events`** |
| `issue` | GitHub/GitLab issue | 10 / 60s | Faults auto-file issues titled `[<dedup_key>]`; recoveries search by the marker, comment and close (no match = harmless skip); `provider` github\|gitlab; not an incident manager — keep PagerDuty/Opsgenie on the escalation chain |
| `clawbot` | ⚠️ Experimental ClawBot | 10 / 60s | See the section below |

### Experimental channel: clawbot (WeChat ClawBot, iLink protocol)

**The only channel that cannot cold-start**: the platform lets a bot reply only inside a window the user opens by messaging it first (24h, roughly ten replies per inbound message). Unattended alerting **must not** depend on it — pair it with a real delivery channel (`wecom_app`, `qqbot`, ...) and treat it as a convenience echo while someone is around.

- **QR onboarding**: pick `clawbot` (or `qqbot`) in the channels page and click "Scan with WeChat"; the server drives the official QR flow and writes the credentials back into the channel (see the QR endpoints in [api.md](api.md)). The minimal manual config is `bot_token`; optional fields are `ilink_bot_id`, `baseurl` (business API base returned on confirmation) and `openid` (reply recipient).
- **iLink protocol**: the fixed login origin is `https://ilinkai.weixin.qq.com`; after QR confirmation business calls go to the returned `baseurl` (or the `api_base`/`baseurl` config override). Common headers are `iLink-App-Id: bot` and `iLink-App-ClientVersion: 196608` (3.0.0); bot calls add `AuthorizationType: ilink_bot_token`, `Authorization: Bearer <bot_token>` and `X-WECHAT-UIN`.
- **Architecture (the stateful session layer lives in the core)**: the `internal/clawpoll` runner persists the `getupdates` cursor per bot identity (`ilink_bot_id`, or a token fingerprint `tok-<hash>` when absent) in `claw_cursors` (migration 019, sqlite/postgres), and stores reply-context tokens + remaining quota into `claw_sessions` (migration 018); the adapter stays stateless — `ConsumeClawSession` atomically reserves one quota slot and returns the context at send time, `RefundClawSession` gives the slot back on a failed send (the SMTP quota Refund rule). Injection mirrors the SMTP limiter: `channel.SetClawSessions(db)` wired in main. A `getupdates` `-14` (account session paused) pauses polling for that bot for one hour.
- **Send semantics**: `sendmessage` `ret=-2` or an `errmsg` containing `prepare failed` → permanent error (`http 400`, never retried, even when `ret` is 0); `ret=-14` → permanent error that also flags the session paused; any other non-zero `ret` → `http 400`.
- **Platform limits**: private chat only, no groups, single binding per bot; only private-chat text messages are accepted as inbound windows (`group_id` non-empty, the bot's own echo `message_type=2`, unfinished `message_state=1`, missing `from_user_id`/`context_token` and text-less items are skipped). The openid comes from the QR-confirmed `ilink_user_id` or from inbound messages the core registers.
- **Error semantics**: no session / expired window / exhausted quota → permanent errors (`http 400`, never retried) whose text names the fix ("message the bot first"). A successful QR binding does not mean the channel can send yet: message the bot in WeChat first to open the reply window, then click "Send test" or wait for delivery; before that the UI tells the user to message the bot first.
- **Health probing caveat**: probes consume reply quota; with no live session the channel honestly shows degraded — which is its true state.
## 3. Dispatcher responsibilities (what adapters do not handle)

1. **Retry**: exponential backoff (1s/2s/4s/8s/16s), at most 5 attempts; 4xx (except 429) is not retried (retrying a configuration error is pointless).
2. **Rate limiting**: per-channel token bucket (parameters take the smaller of `RateLimit()` and the configuration).
3. **Audit**: every attempt lands in `deliveries` (status/attempt/response code/error digest).
4. **Health probing**: 5 consecutive failures → `channels.health_status=degraded` → UI marker + optional admin notification that "it is time to switch channels" (survey strategy report principle 5: the default configuration always has ≥2 channels).
5. **Daily budget** (implemented in v0.3.1): a channel configured with `daily_budget_events: N` trips once it delivered N distinct events for the local day (COUNT(DISTINCT notification_id) with status=sent from the deliveries ledger, since local midnight) — the dispatcher skips and audits (`skipped:daily_budget`) without blocking other channels, and fails open when the ledger query errors (a broken counter must never silence alerts). Recommended for paid channels.

## 4. Message rendering (the render package)

- Template matrix: `(severity × channel_family × lang)`; two sets are embedded, zh-CN / en-US, with fallback to zh-CN.
- Channel family differences: IM channels use their own Markdown dialects (WeCom markdown / DingTalk markdown / Feishu post / Telegram HTML); SMTP uses HTML; webhook uses structured JSON.
- A notification always includes: a title (severity icon + camera_name/zone + event digest), a body, a snapshot thumbnail (when `snapshot_url` exists and the channel supports it), a timestamp (RFC 3339 + local timezone), and a source marker (MiBeeBell footer + rule name).
- **Title prefix**: fault = `<icon>【<level>】<original title>` (e.g. `❌【错误】`, `🚨【CRITICAL】`); **recovery = `✅【已恢复】` / `✅【RESOLVED】`** — the fault's severity icon is no longer reused (previously "heartbeat recovered" went out as `❌【错误】`, and Alertmanager's resolved and firing carry exactly the same title, so the push side could not tell them apart). `【…】` tags that arrive with the source's own title (`【生产】`, `【P1】`) are content and are kept verbatim; only the renderer's own severity/recovery prefix is recognized and de-duplicated on re-render.
- **Delivery convention for recoveries** (`RenderedMessage.Resolved`): the severity field keeps the original alert's level (it says "what recovered"), but the channel must not treat it as a fault — push channels are always at normal priority (no emergency, no breaking through Focus), incident channels close by dedup_key (PagerDuty resolve / Opsgenie close); see the §2a/§2b tables.
- **Webhook payload** (`POST` JSON, optional `X-MiBeeBell-Signature: sha256=<HMAC>`):

  | Field | Description |
  |---|---|
  | `title` / `body` | The rendered title and body |
  | `severity` | The original alert's level (kept on recovery too) |
  | `resolved` | `true` = a recovery notification |
  | `dedup_key` | The fault↔recovery pairing key (the same dedup key as on the ingest side) |
  | `event_id` | The id of the event that triggered the notification |
  | `lang` / `snapshot_url` | Rendering language / snapshot URL |

- v0.1 templates are fixed and built in; a template marketplace (custom templates) comes in v0.3.

## 5. Adding a new channel (contributor view)

1. Create a package under `internal/channel/<name>/`, implement `Channel` + register in `init()`;
2. Add a configuration block under the `channels:` section of config.yaml to enable it — **no core code changes**;
3. Unit tests: httptest simulating the platform API (three cases: success / rate limit / 4xx);
4. Add a row to the documentation table (rate-limit declaration + credential fields).

## Bell federation forward (bell-forward, federation M0)

The member-station → aggregator reporting channel: POSTs the **event after
notification** as a flat webhook payload to the aggregator's ingest URL (federation
metadata `version/origin/site/forwarded_at` rides along as extra top-level keys the
ingest parser ignores). The aggregator needs zero changes; rate
limit 30/min; optional outbound proxy.

- Config: `url` (required), `site` (site name, prefixes the dedup_key and rides the
  envelope, default `bell`), optional filtering `source`/`type`/`severity_gte`/
  `tags`/`expr` (rule selector syntax; empty = forward everything; an invalid
  expression fails at build time and filters fail closed), `proxy`;
- Semantics: `dedup_key` carries the site prefix (no cross-site collisions);
  recoveries forward with their fault (hub incident channels close as usual);
  events whose source starts with `bell-` are never re-forwarded (anti-loop,
  skipped silently);
- Full aggregator setup: the federation section of [multi-tenant.md](multi-tenant.md).

## Channel health check (P0-2, off by default)

Settings → System & retention → Channel health probe (the `health_check:` section). When enabled, a probe message is sent to every enabled channel at the set interval (the same path as the manual "Send test", with a 🩺 marker in the title); an ok↔degraded flip raises the `mibee-bell/channel.unhealthy` self-alert (dedup key `channel-unhealthy-<name>`, paired with resolved), and the health state is written to `channels.health_status` (the delivery path maintains the same column). Metric `bell_channel_checks_total{channel,result}`.

## Universal URL import/export & scripting (#129)

Channels page "Import URLs" / `POST /api/v1/channels/import` accepts Apprise / Shoutrrr / `bell://` URLs (line per URL) and reports unsupported schemes explicitly; `GET /api/v1/channels/export?include_secrets=1` exports `bell://` URLs (credentials masked by default); `POST /api/v1/channels/{name}/notify` (CLI `mibee-bell notify`) sends arbitrary notifications. `mibee-bell import` migrates URL lists, rule packs, Alertmanager, Grafana OnCall and Opsgenie exports with a readable unsupported list — see [automation.md](automation.md).
