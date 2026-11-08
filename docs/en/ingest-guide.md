# MiBeeBell ingest guide (how events get into Bell)

[中文](../ingest-guide.md) | **English**

> **Getting a token**: general webhook tokens are managed under "Ingest tokens" on Bell's settings page (or `POST /api/v1/ingest-tokens`); add/remove takes **immediate effect**; `config.yaml`'s `ingest.webhook_tokens` is only used to seed on first startup (ADR-034).

> Written for senders: any monitoring/alerting system, script, or IoT service. Endpoint contract details are in `docs/api.md` (the ingest endpoints are an **externally stable contract from v0.1**: fields are only ever added, never semantically changed); this guide answers "how do I hook my system up". Example addresses use the documentation-reserved range `192.0.2.10` — replace it with your Bell instance's address.

## 1. Overview of the four ingest endpoints

| Entry | Endpoint | Auth | Format | Good for |
|---|---|---|---|---|
| **General webhook** | `POST /api/ingest/webhook/{token}` | Token in the URL (configured in `ingest.webhook_tokens`; each token binds one `source`) | Bell envelope JSON | Home-grown systems, scripts, anything that can POST JSON |
| **Alertmanager compat** | `POST /api/ingest/alertmanager` | None (intranet-exposed surface; requires `ingest.alertmanager: true`) | Native Prometheus Alertmanager webhook JSON | **Prometheus / Alertmanager / Grafana with zero changes** |
| **PagerDuty Events v2 compat** | `POST /api/ingest/pagerduty` | None (requires `ingest.pagerduty: true`) | Native PagerDuty Events API v2 JSON | **Any tool with a built-in "Send to PagerDuty" option** (NetApp/OpenSearch/…) with zero changes; the landing spot for Opsgenie migrations |
| **Simple JSON** (ntfy/Gotify shape) | `POST /api/ingest/simple` | None (requires `ingest.simple: true`) | `{title,message,priority,tags}` with tolerant aliases | Homelab bridging ecosystems with zero changes |
| **Grafana native** | `POST /api/ingest/grafana` | None (requires `ingest.grafana: true`) | Both Grafana unified-alerting and legacy panel-alert shapes | **Grafana connects directly, no Alertmanager contact point needed** |
| **Bark compat route** | `GET/POST /{key}`, `/{key}/{title}/{body}`, `POST /{key}` (JSON) | The key is the identifier (`ingest.bark_compat: true`) | Bark parameters | **The existing Bark ecosystem** (NAS/Docker notification scripts) migrates in with zero changes |
| **MQTT** | `{prefix}/health/+`, `{prefix}/event/+` | Broker account | mibee-nvr topic whitelist | MiBee NVR (in-ecosystem only) |

A successful ingest = **202 `{"event_id":...}`**; it only means the event entered the bus, not that it was notified (notification outcomes are in notification history / delivery records) — ingest and dispatch are asynchronous, and the API never 5xx's because of a channel failure.

## 2. General webhook: the Bell envelope contract

```bash
curl -X POST "http://192.0.2.10:9080/api/ingest/webhook/<your-token>" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"error","title":"客厅摄像头离线",
       "body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom",
       "tags":{"site":"home"},"resolved":false,
       "dedup_key":"myapp/device_lost/cam-livingroom"}'
```

| Field | Required | Notes |
|---|---|---|
| `type` / `title` | at least one | Event type / title (title defaults to type) |
| `severity` | No | `info\|warning\|error\|critical`, defaults to warning |
| `body` | No | Body text |
| `source_ref` | No | Identifies the event's subject (one of the cooldown dimensions) |
| `tags` | No | Arbitrary k/v; rules can match on subsets to route |
| `resolved` | No | `true` = a recovery event (skips dedup/cooldown; cancels the escalation chain and the cooldown deferral) |
| `dedup_key` | No | Defaults to the automatic `source/type/source_ref`; **use the same key for firing and resolved to pair them into one closed incident** (Alertmanager groupKey semantics) |
| `lang` | No | Notification language: `zh-CN` (default) / `en-US`. **Declared by the sender** — when multiple teams share one Bell, each team can request its own language; undeclared falls back to the global `render.default_lang`, and unknown values fall back to `zh-CN` |

**Multi-project sharing and routing isolation**: issue each sender its own token, and bind the token to a `source` (e.g. `mibee-steward` / `mibee-nvr`). Bell rules route on `source` — different projects can share one instance without crossing wires (events, silences, rules, escalations are all scoped by source); notification languages are likewise scoped by the event's `lang`.

## 3. Adaptation matrix for third-party systems

| System | How to hook up | Modification cost |
|---|---|---|
| **Prometheus / Alertmanager** | Add `webhook_configs: - url: http://192.0.2.10:9080/api/ingest/alertmanager` to alertmanager.yml | **Zero changes** (firing/resolved auto-pair) |
| **Grafana** (unified alerting) | Pick the **Alertmanager** contact-point type pointing at the same URL | **Zero changes** |
| **Any script / cron / CI** | curl POST to the general webhook (template above; severity tolerates industry synonyms crit/down/fatal/sev1/…) | One line |
| **Zabbix 6+** | Deploy `deploy/zabbix/` (official media-type script, packaged on the Zabbix side) | One-time setup |
| **Existing Bark-ecosystem scripts** | Swap the old `api.day.app/yourkey` for `http://192.0.2.10:9080/yourkey` | Just change the domain |
| **Zabbix / PRTG / Uptime Kuma / WeCom-bot formats etc.** | Thin adapter layer: a script/middleware maps each vendor's JSON into the Bell envelope, then POSTs to the general webhook | A ten-ish-line conversion script (field mapping: each vendor's severity/title/body → the envelope trio + dedup_key) |
| **syslog / SNMP trap / email parsing** | Same idea — build the conversion layer first | Same as above |

> The adapter layer does not need to be deployed next to Bell — any machine that can reach both the source system and Bell works; Bell only trusts the envelope that arrives.

### Thin-adapter example (Uptime Kuma → Bell, ten lines of Python)

```python
# Uptime Kuma's webhook payload -> the Bell envelope
import json, urllib.request
def handler(payload):  # mount on any small service / cloud function
    body = json.dumps({
        "type": "uptime_monitor", "severity": "error" if payload["heartbeat"]["status"] == 0 else "info",
        "title": f'{payload["monitor"]["name"]}: {"DOWN" if payload["heartbeat"]["status"] == 0 else "UP"}',
        "source_ref": payload["monitor"]["name"],
        "resolved": payload["heartbeat"]["status"] == 1,
    }).encode()
    urllib.request.urlopen(urllib.request.Request(
        "http://192.0.2.10:9080/api/ingest/webhook/<your-token>", body,
        {"Content-Type": "application/json"}))
```

## 4. Verification and troubleshooting

```bash
curl http://192.0.2.10:9080/healthz                       # liveness
# Did the event land in the store? After logging in:
curl -H "Authorization: Bearer $TOKEN" "http://192.0.2.10:9080/api/v1/events?source=<your-source>&limit=5"
# Wrong token → 404; bad format (e.g. severity out of range) → 400; landed but no notification → check whether a rule matches that source/type
```

Admin-side logs (fnOS deployment): `/var/log/apps/mibee-bell.log`.

## 4.5 Source heartbeat monitoring (dead man's switch)

Event pushes answer "what happened"; the heartbeat answers "**is the source still alive**" — an offline device usually pushes nothing at all anymore, which is exactly the moment an alert is most needed.

1. Set a timeout on the ingest token (Settings → Ingest tokens → Edit → Heartbeat timeout, e.g. `300` seconds; API: `PUT /api/v1/ingest-tokens/{id}` with `heartbeat_timeout_s`);
2. The sender beats regularly at **1/3–1/2 of the timeout** cadence (cron or a systemd timer both work):

```bash
# crontab: beat once every 2 minutes (for a 300s timeout)
*/2 * * * * curl -s -X POST http://192.0.2.10:9080/api/ingest/heartbeat/<token> >/dev/null
```

3. No beat within the threshold → Bell automatically generates one `heartbeat.timeout` (error severity, `source` = the token's bound source) that **goes through the normal pipeline** — routed by that source's rules, silenceable, auto-paired with a resolved on recovery; no alert before the first beat (no baseline).

Interpretation: `404` = mistyped token; `429` = beating too often (>0.5/s); search `heartbeat` in the Notification Center for past timeouts.

## 5. PagerDuty v2 endpoint essentials

`POST /api/ingest/pagerduty` (enabled by `ingest.pagerduty: true`); the payload shape follows
`events.pagerduty.com/v2/enqueue`:

- `event_action`: `trigger` → an alert; `resolve` → a recovery (auto-paired with the
  trigger sharing the same `dedup_key`); `acknowledge` → recorded at info severity with a
  `pd_action` tag (visible but non-intrusive)
- `payload.severity`'s four-level vocabulary maps straight onto Bell's; `payload.summary/source` →
  title/SourceRef; `payload.custom_details` is shallow-expanded into `pd_detail_*` tags;
  `images[0].src` → `snapshot_url`
- The 202 response carries the PD-compatible `{"status":"success","dedup_key":...}`
- The Bell-side `source` is fixed to `pagerduty` (routing/silencing/isolation scoped by source)

## 6. Simple JSON endpoint essentials

`POST /api/ingest/simple` (enabled by `ingest.simple: true`). Tolerant fields: the body text is
taken from whichever of `message`/`body`/`text` is present, and `title` defaults to "notification";
severity precedence = explicit `severity` > a level word inside `tags` (ntfy convention) >
`priority` (numbers 0-3→info, 4-6→warning, 7-10→critical; or strings low/default/high/urgent/max)
> info. `topic` (ntfy convention) can carry the `source_ref`. The `source` is fixed to `simple`.

## 7. Grafana endpoint essentials

`POST /api/ingest/grafana` (enabled by `ingest.grafana: true`). Both the unified-alerting shape
(`status: firing|resolved` + `alertUid`) and the legacy panel-alert shape (`state:
alerting|ok` + `ruleId`) are recognized: `ruleTags.severity` takes precedence, defaulting to
firing→error, no_data/execution_error→warning, everything else→info; `imageUrl` → `snapshot_url`;
firing/resolved pair via `alertUid` (or ruleId). The `source` is fixed to `grafana`.
