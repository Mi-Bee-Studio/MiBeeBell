# MiBeeBell ingest guide (how events get into Bell)

[中文](../ingest-guide.md) | **English**

> **Getting a token**: ingest tokens are managed under "Ingest tokens" on Bell's settings page (or `POST /api/v1/ingest-tokens`); add/remove takes **immediate effect**. **A fresh install ships a built-in default token `mibee`** (speaking only the MiBee internal envelope protocol); log in and hit "Show full URLs" on the settings page to retrieve its ingest address. `config.yaml`'s `ingest.webhook_tokens` is only used to seed on first startup (ADR-034).

> Written for senders: any monitoring/alerting system, script, or IoT service. Endpoint contract details are in `docs/api.md` (the ingest endpoints are an **externally stable contract from v0.1**: fields are only ever added, never semantically changed); this guide answers "how do I hook my system up". Example addresses use the documentation-reserved range `192.0.2.10` — replace it with your Bell instance's address.

## 1. Overview: one universal URL + one internal contract URL

| Entry | Endpoint | Auth | Format | Good for |
|---|---|---|---|---|
| **Universal smart entry** | `GET/POST /hook/{token}` (Bark path form adds `/{title}/{body}`) | Token in the URL + **the token's enabled protocol set** | Auto-detected: MiBee envelope / Alertmanager / Grafana / PagerDuty / ntfy·Gotify / Bark / Feishu / WeCom / DingTalk | **One URL for every system** — responses are even written back in the detected protocol's own envelope, so senders' existing error handling keeps working |
| **MiBee internal protocol** | `POST /api/ingest/webhook/{token}` | Token in the URL | Bell envelope JSON (envelope only, no detection) | The stable contract for Steward / NVR / cameras and other MiBee-series devices; equivalent to the universal entry for envelope payloads |
| **Source heartbeat** | `POST /api/ingest/heartbeat/{token}` | Token in the URL | Empty body | Dead man's switch (see §4.5) |
| MQTT / email | Broker account / IMAP | See config | In-ecosystem only | |

A successful ingest = the event entered the bus (the response is written back per protocol; Bell-shape is `202 {"event_id":...}`); it does not mean it was notified (notification outcomes are in notification history / delivery records) — ingest and dispatch are asynchronous, and the API never 5xx's because of a channel failure.

### How the universal entry detects

Payloads are classified by a **feature cascade**. Seven protocols (MiBee envelope / Alertmanager / Grafana / PagerDuty / ntfy·Gotify / Bark / Feishu) never collide in feature detection and can all be enabled together on one URL — they render as **lit-up multi-select tags** when creating a token. The one exception is WeCom/DingTalk: their minimal text/markdown payloads are byte-identical and cannot share one URL without ambiguity, so the UI offers them as a **radio pair** (pick one, or neither). Legacy upgraded tokens that enabled both resolve by the WeCom default with a `compat.ambiguous` tag on the event, and converge as soon as the token is edited and saved. `at`/`link`/`actionCard`/`feedCard` = DingTalk, `news`/`template_card` = WeCom, and DingTalk sign-mode query params (`?timestamp=&sign=`) mark DingTalk too.

A disabled protocol is rejected in that protocol's own envelope (`protocol_disabled`). Give a Grafana token just grafana; give a DingTalk sign-mode robot a dingtalk-picked token with a `bot_secret` — no cross-talk. **DingTalk sign-mode senders**: tools usually append `&timestamp=…&sign=…` to the URL, so set the robot webhook to `/hook/{token}?` (with the trailing `?`) — only then do the appended parameters land in the query and get verified.

## 2. The MiBee internal protocol: the Bell envelope contract

```bash
curl -X POST "http://192.0.2.10:9080/api/ingest/webhook/<your-token>" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"error","title":"客厅摄像头离线",
       "body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom",
       "tags":{"site":"home"},"resolved":false,
       "dedup_key":"myapp/device_lost/cam-livingroom"}'
```

Sending the same envelope to `/hook/{token}` behaves identically (the envelope sits first in the detection cascade — internal senders are never misclassified).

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
| **Prometheus / Alertmanager** | Add `webhook_configs: - url: http://192.0.2.10:9080/hook/<token>` to alertmanager.yml | **Zero changes** (firing/resolved auto-pair) |
| **Grafana** (unified alerting) | Point a **webhook** contact at `/hook/<token>` (or pick the Alertmanager contact type — identical shapes decode through the Alertmanager branch, same result) | **Zero changes** |
| **Any tool with a built-in "Send to PagerDuty" option** | Swap the PD URL for `http://192.0.2.10:9080/hook/<token>` | Just change the URL (`trigger`/`resolve` auto-pair on `dedup_key`; `acknowledge` records info without noise) |
| **ntfy / Gotify bridges** | POST ntfy JSON (with `topic`) or Gotify (`title/message/priority`) to `/hook/<token>`; ntfy header mode (plain text + `X-Title`-style headers) is accepted too | Just change the URL |
| **Existing Bark-ecosystem scripts** | Swap the old `api.day.app/yourkey` for `http://192.0.2.10:9080/hook/<token>` (`yourkey` = your Bell token) | Just change the URL |
| **Existing scripts targeting Feishu/WeCom/DingTalk group robots** | Swap the robot webhook for `/hook/<token>` (responses still mirror the platform envelope; trailing `?` for DingTalk sign mode) | Just change the URL; configure `bot_secret` for DingTalk sign mode |
| **Any script / cron / CI** | curl POST the envelope (template above; severity tolerates industry synonyms crit/down/fatal/sev1/…) | One line |
| **Zabbix 6+** | Deploy `deploy/zabbix/` (official media-type script, packaged on the Zabbix side) | One-time setup |
| **Uptime Kuma / PRTG / syslog / SNMP trap** | Thin adapter layer mapping into the envelope, then POST | A ten-ish-line conversion script |

> The adapter layer does not need to be deployed next to Bell — any machine that can reach both the source system and Bell works; Bell only trusts the payload that arrives.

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
# Wrong token → 404; bad format (e.g. severity out of range) → 400; protocol not enabled → 403 (inside the IM envelope for robots)
# Landed but no notification → check whether a rule matches that source/type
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

## 5. PagerDuty essentials (via the universal entry)

POST the `events.pagerduty.com/v2/enqueue` shape to `/hook/<token>`:

- `event_action`: `trigger` → an alert; `resolve` → a recovery (auto-paired with the
  trigger sharing the same `dedup_key`); `acknowledge` → recorded at info severity with a
  `pd_action` tag (visible but non-intrusive)
- `payload.severity`'s four-level vocabulary maps straight onto Bell's; `payload.summary/source` →
  title/SourceRef; `payload.custom_details` is shallow-expanded into `pd_detail_*` tags;
  `images[0].src` → `snapshot_url`
- The 202 response carries the PD-compatible `{"status":"success","dedup_key":...}`
- The Bell-side `source` defaults to `pagerduty` unless the token binds one (routing/silencing/isolation scoped by source)

## 6. Simple JSON (ntfy/Gotify) essentials (via the universal entry)

Tolerant fields: the body text is taken from whichever of `message`/`body`/`text` is present,
and `title` defaults to "notification"; severity precedence = explicit `severity` > a level word
inside `tags` (ntfy convention) > `priority` (numbers 0-3→info, 4-6→warning, 7-10→critical; or
strings low/default/high/urgent/max) > info. `topic` (ntfy convention) can carry the
`source_ref`. The `source` defaults to `simple` unless the token binds one.

## 7. Grafana essentials (via the universal entry)

Both the unified-alerting shape (`status: firing|resolved` + `alertUid`) and the legacy
panel-alert shape (`state: alerting|ok` + `ruleId`) are recognized: `ruleTags.severity` takes
precedence, defaulting to firing→error, no_data/execution_error→warning, everything else→info;
`imageUrl` → `snapshot_url`; firing/resolved pair via `alertUid` (or ruleId). The `source`
defaults to `grafana` unless the token binds one.

## 8. v0.2.x → v0.3 migration (breaking)

- The five unauthenticated global endpoints and the three fixed robot routes are **removed**: `POST /api/ingest/{alertmanager,pagerduty,simple,grafana}`, the root Bark route, and `/api/ingest/{feishu,wecom,dingtalk}-bot/{token}` — repoint everything at `/hook/{token}` (enable the matching protocol on that token; payload and response shapes are unchanged)
- The `config.yaml` switches `ingest.{alertmanager,pagerduty,simple,grafana,bark_compat}` no longer exist (ignored without error)
- Existing Bark scripts: `api.day.app/<key>/...` → `http://<bell>/hook/<token>/...`
- Token protocol sets: existing tokens are backfilled to ALL protocols on upgrade (behavior unchanged); new tokens default to `webhook` only
