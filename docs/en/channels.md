# Channel adapter specification (v0.3 current state; historical design notes included)

[中文](../channels.md) | **English**

> Principle (design iron rule 3): **one channel, one file, one interface**. When a channel platform changes its policies, only the adapter dies.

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

All five support the `proxy` outbound proxy and `api_base` overrides. With this, every v0.1–v0.3 roadmap channel (8+3+5 = 16 types) is wired; with the plugin channel `sms_aliyun` and `bell-forward` there are 18 registered types; the long tail is extended separately via nikoksr/notify fallback adapters (Send is delegated to the library, while retry/audit stay in our own hands; see survey §2.3).

## 2c. Plugin-framework channels (#73, 2026-12-15)

| type | Channel | Rate-limit declaration | Notes |
|---|---|---|---|
| `sms_aliyun` | Aliyun SMS (plugin pilot) | 30 / 60s | Dysmsapi SendSms signed GET (HMAC-SHA1, pure Go, no SDK); template `${content}` variable = rendered title+body (500-char truncation, recoveries prefixed 【已恢复】); errors pass through only the API Code/Message; `api_base`/`proxy` supported. Built on the plugin manifest contract — see [plugin-dev spec](plugin-dev.md).

## 3. Dispatcher responsibilities (what adapters do not handle)

1. **Retry**: exponential backoff (1s/2s/4s/8s/16s), at most 5 attempts; 4xx (except 429) is not retried (retrying a configuration error is pointless).
2. **Rate limiting**: per-channel token bucket (parameters take the smaller of `RateLimit()` and the configuration).
3. **Audit**: every attempt lands in `deliveries` (status/attempt/response code/error digest).
4. **Health probing**: 5 consecutive failures → `channels.health_status=degraded` → UI marker + optional admin notification that "it is time to switch channels" (survey strategy report principle 5: the default configuration always has ≥2 channels).
5. **Daily budget**: paid channels trip on `daily_budget_events` (at the cap → skip and record an audit entry, without blocking other channels).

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
