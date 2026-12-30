# MiBeeSteward integration guide

[中文](../../integrations/steward.md) | **English**

MiBeeSteward (the on-site discovery / probing platform) can forward asset-change, probing and collector liveness events from **Settings → Notification settings** to an external alert center as a **standard alert envelope** (the Webhook channel's `alert` payload format). MiBeeBell is its standard receiver: Steward detects and dispatches events, while Bell handles dedup, cooldown, silences, escalation and multi-channel delivery.

```
Steward ──POST /hook/{token} (alert envelope)──▶ Bell pipeline ──▶ channels (Feishu / QQ bot / ClawBot…)
```

## 1. Register an ingest token in Bell

In Bell **Settings → Ingest & tokens → New token**, set name and default source to `mibee-steward` and keep protocols at `webhook` (both the MiBee envelope and the standard alert envelope are decoded by this protocol). The full token is shown only once at creation — copy it:

```
http://<bell-host>:9080/hook/<mibee-steward token>
```

## 2. Create a Webhook channel in Steward

In Steward **Settings → Notification settings → Notification channels → Create channel**:

- **Channel type**: Webhook
- **Webhook URL**: `http://<bell-host>:9080/hook/<token>` (the Bell path is `/hook/<token>`, not the legacy `/api/ingest/webhook/<token>`)
- **Payload format**: standard alert envelope (`format: alert`)
- **Event source identifier**: `mibee-steward` (default is fine; override it when several Steward instances feed one Bell)
- Leave headers empty and keep the channel enabled, then save.

Click "Test channel" on the channel row: Steward sends a `type: test` notification; a notification from source `mibee-steward` should appear in the Bell Notification Center.

## 3. Configure notification rules in Steward

On the same page switch to **Notification rules → Create rule** and create one rule per event type: pick any name (e.g. `bell-device-lost`), scope **All devices**, channel `mibee-bell` (the channel created above) and cooldown 30 minutes. Cover all 12 event types:

| Event type | Meaning | Severity | Notes |
|---|---|---|---|
| `device_lost` | Device lost | error | Pairs with recovery by `source_ref` |
| `device_recovered` | Device recovered | info | `resolved: true` and the same `dedup_key` as the loss |
| `device_added` | Device added | info | Newly discovered device entered the inventory |
| `device_changed` | Device changed | warning | Identity / attribute change |
| `speaks_with_new` | New device session | warning | Passive observation of a new conversational peer |
| `listen_port_added` | New listening port | warning | Device opened a new listening port |
| `probe_failed` | Probe failed | error | 3 consecutive failures for one (target × vantage) track |
| `probe_recovered` | Probe recovered | info | First success after a failure |
| `agent_offline` | Collector offline | error | No report for over 10 minutes |
| `agent_recovered` | Collector recovered | info | Reporting resumed after offline |
| `quality_degraded` | Quality degraded | error | 15-minute window drop vs baseline confirmed across tracks |
| `quality_recovered` | Quality recovered | info | Degradation episode ended |

![Steward notification rules: all 12 event types bound to the Bell channel (redacted)](../../images/steward-notifications.webp)

> Recovery events carry the same `dedup_key` as the fault they resolve (for example `device_recovered` still uses `mibee-steward/device_lost/<source_ref>`). Bell pairs them with the newest firing notification by `dedup_key` and delivers the "resolved" message through the fault's rule, original severity and escalation targets — no second channel setup is needed for recoveries.

## 4. Alert envelope contract and Bell routing

Fields sent by Steward's `alert` format:

```json
{
  "type": "device_lost",
  "severity": "error",
  "title": "Device Lost: cam-01",
  "body": "Device: cam-01\nIP: 192.0.2.10\n...",
  "source": "mibee-steward",
  "source_ref": "aa:bb:cc:dd:ee:ff",
  "tags": { "device_name": "cam-01", "ip_address": "192.0.2.10", "device_type": "camera" },
  "resolved": false,
  "dedup_key": "mibee-steward/device_lost/aa:bb:cc:dd:ee:ff",
  "occurred_at": "2026-08-22T00:02:43Z"
}
```

- `severity` mapping: `device_lost` / `probe_failed` / `agent_offline` / `quality_degraded` → error; recoveries and additions → info; identity changes / new sessions / new ports → warning. Steward never emits critical — escalation is the receiver's job through Bell rules and escalation chains.
- `source_ref` is the stable device identity (MAC, falling back to IP / name); `dedup_key` is `<source>/<type>/<source_ref>`, giving Bell per-device cooldown accounting.

**Recommended Bell routing rules** (replace channel names with your own):

| Bell rule example | Match | Suggested channels |
|---|---|---|
| `steward-test` | `source=mibee-steward, type=test` | All channels (Feishu + QQ + WeChat ClawBot), dedup/cooldown 0 for repeatable tests |
| `steward-device-lost` / `steward-agent-offline` | matching types | Feishu + QQ + WeChat ClawBot (key state events) |
| `steward-probe-failed`, recovery/change/session/port/quality types | matching types | Feishu + QQ bot (primary push) |
| `steward-fallback` | `source=mibee-steward` | Primary push fallback, priority number after specific rules (e.g. 140) |

Recovery events use the paired fault rule when a firing notification exists; standalone recoveries are still handled by the `steward-*-recovered` rules.

## 5. Verification

1. Click "Test channel" on the Steward channel row → `Test Notification` appears in Bell's Notification Center (source `mibee-steward`); expand it and confirm every channel's delivery row is sent;
2. Wait for the next real device-lost / probe-failed event (or fire a test rule) and check **Notification Center → trace view** for source `mibee-steward` and the matched rule;
3. Steward's notification bell / log shows `sent`, matching Bell's notification record.

Related docs: [Channels](../channels.md) · [Routing rule fields and priorities](../user-guide.md#74-connecting-mibeenvr-and-mibeesteward) · [Universal ingest guide](../ingest-guide.md)
