# MiBeeNvr integration guide

[中文](../../integrations/mibeenvr.md) | **English**

MiBeeNvr (the open-source NVR) ships a built-in "alert notification" outbound capability: it POSTs camera offline/frame freeze, storage health, motion detection, AI events, doorbell, GB28181 alarms and more as `mibee-alert/1` JSON payloads to a webhook receiver. MiBeeBell is that receiver, out of the box — direct, zero conversion.

```
NVR ──POST /hook/{token}──▶ MiBeeBell pipeline ──▶ channels (WeCom/TG/email…)
```

## 1. Register an ingest token

Create a dedicated token for the NVR in the Bell web UI under **Settings → Ingest & tokens → New token**: name/default source `mibee-nvr` (its `source` is attributed to `mibee-nvr`, which later rules match on) and protocols left at `webhook`; the full token is shown only once at creation. On a fresh instance you can also seed it in `config.yaml` (first-start seed only — managed via web/API afterwards):

```yaml
ingest:
  webhook_tokens:
    - token: "nvr-ingest-9f3k2"     # any random string; it exists only on the NVR and Bell sides
      default_source: "mibee-nvr"
```

On the NVR side (Settings → Notifications, or the `notifications:` config section), point the receiver at:

```yaml
notifications:
  enabled: true
  sinks:
    - name: "bell"
      url: "http://<bell-host>:9080/hook"   # the NVR appends the token: /hook/<token>
      token: "nvr-ingest-9f3k2"
```

In the NVR UI under **Settings → Notifications**, edit/add a sink: URL `http://<bell-host>:9080/hook` (the NVR appends the token as `/hook/<token>`), token set to the same value, and event types left empty for all events; save and restart the NVR once as prompted so the notification configuration takes effect. Matching tokens on both sides is all it takes. The NVR panel's "Send test alert" button sends the `notify.test` type, bypassing the NVR-side event filter and going straight through — **but Bell's pipeline gates work as usual**:

- consecutive similar tests run into **simagg** (similarity aggregation) and **dedup** (all `notify.test` events share the `mibee-nvr/notify.test/system` dedup key, 60s window) — change the title and wait 60+ seconds between repeated tests;
- `notify.test` is `warning`-severity by default; UI-created rules now default to persist filter `1` (notify on first occurrence), so tests go straight through — only rules you deliberately set to "N occurrences" will hold a test back.

## 2. What the NVR sends

```json
{
  "schema": "mibee-alert/1",
  "event_id": "<uuid>",
  "occurred_at": "2026-10-25T04:05:06Z",
  "type": "camera.connection",
  "severity": "error",
  "title": "Camera offline: Studio",
  "source_ref": "cam-fa049182",
  "dedup_key": "mibee-nvr/connection/cam-fa049182",
  "resolved": false,
  "snapshot_url": "http://<nvr-host>:9090/api/ai/events/42/snapshot?api_key=mbv_...",
  "tags": { "camera_name": "Studio" }
}
```

Bell's ingest mapping: `type/severity/title/body/tags` pass through; `source_ref` passes through (= the camera ID; the cooldown and routing dimension); `dedup_key` overrides the default key; `resolved:true` pierces dedup/cooldown/silence and marks a recovery.

The NVR-side UI (Settings → Notifications): put `http://<bell-host>:9080/hook` in the sink URL and the token in its own field (never echoed back); "Send test alert" shows delivered/failed counters (screenshot host redacted):

![NVR alert notification sink configuration](../../images/nvr-alert-sink.webp)

**Event type vocabulary** (additions only, semantics never change; unknown types take the default rules):

| type | Description | Pairing |
|---|---|---|
| `camera.connection` | Offline / recovery | same `dedup_key`, the recovery side carries `resolved:true` |
| `camera.freeze` | Frame freeze / recovery | same as above |
| `camera.stream` / `camera.quality` | Stream anomaly / quality switch | — |
| `camera.motion` | ONVIF motion detection (high frequency; relies on pipeline aggregation) | — |
| `ai.detection` | AI event (carries `snapshot_url`) | — |
| `doorbell.ring` | Doorbell ring → resolved on answer/decline/hang-up | same `dedup_key` |
| `storage.health` | Storage fault / recovery | same `dedup_key` |
| `gb28181.alarm` | GB28181 device alarm | — |
| `camera.added` | Camera added | — |
| `notify.test` | NVR test button | — |

**Snapshot links**: `snapshot_url` is an image URL directly GET-able on the NVR side (the key rides in the query string). AI/doorbell frames are immutable and cacheable; the `camera.motion` one is a live frame (fetching it always gets the latest). All notification channels can display it directly.

## 3. Recommended rule pack

Handle events by kind: state-type events want cooldown + an escalation chain, high-frequency types want aggregation, recovery types want `notify_resolved`. Replace `CHANNEL` below with your channel name.

**Option A: REST import** (running instance; one POST per rule, scripted in a loop):

```bash
BELL=http://127.0.0.1:9080
TOKEN=$(curl -s -X POST $BELL/api/v1/auth/login \
  -H 'Content-Type: application/json' -d '{"password":"<bell-admin-password>"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
CH="chat"   # ← replace with your channel name

post_rule() { curl -s -X POST $BELL/api/v1/rules -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d "$1"; echo; }

# 1) Camera offline: 5-minute cooldown; offline for 15 minutes escalates to the critical channel; recovery notified
post_rule "{\"Name\":\"nvr-camera-offline\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.connection\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"EscalateAfterSeconds\":900,\"EscalateTo\":[\"critical\"],\"NotifyResolved\":true}"

# 2) Frame freeze: the same state-style handling
post_rule "{\"Name\":\"nvr-camera-freeze\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.freeze\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"NotifyResolved\":true}"

# 3) Motion detection: high frequency — 60s dedup + 300s cooldown
post_rule "{\"Name\":\"nvr-motion\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.motion\"},\"Channels\":[\"$CH\"],\"DedupSeconds\":60,\"CooldownSeconds\":300}"

# 4) AI events: 60s dedup (the snapshot rides in the notification)
post_rule "{\"Name\":\"nvr-ai\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"ai.detection\"},\"Channels\":[\"$CH\"],\"DedupSeconds\":60}"

# 5) Doorbell: immediate notification (no cooldown)
post_rule "{\"Name\":\"nvr-doorbell\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"doorbell.ring\"},\"Channels\":[\"$CH\"],\"NotifyResolved\":true}"

# 6) Storage health: severe, needs the escalation chain
post_rule "{\"Name\":\"nvr-storage\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"storage.health\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"EscalateAfterSeconds\":900,\"EscalateTo\":[\"critical\"],\"NotifyResolved\":true}"
```

Temporary do-not-disturb (example: silence motion detection for 8 hours; the `daily` recurring window is not yet exposed by the v0.1 API — the silences API currently supports absolute windows and `dedup_key` shortcuts):

```bash
curl -s -X POST $BELL/api/v1/silences -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"match":{"source":"mibee-nvr","type":"camera.motion"},"duration":"8h","comment":"nighttime do-not-disturb"}'; echo
```

**Option B: first-boot seed** (fresh instance; imported once while the `rules:` table is empty — see ADR-014):

```yaml
rules:
  - name: nvr-camera-offline
    match: { source: mibee-nvr, type: camera.connection }
    channels: [chat]
    cooldown: 5m
    escalate_after: 15m
    escalate_to: [critical]
  - name: nvr-motion
    match: { source: mibee-nvr, type: camera.motion }
    channels: [chat]
    dedup: 60s
    cooldown: 5m
  - name: nvr-ai
    match: { source: mibee-nvr, type: ai.detection }
    channels: [chat]
    dedup: 60s
  - name: nvr-doorbell
    match: { source: mibee-nvr, type: doorbell.ring }
    channels: [chat]
  - name: nvr-storage
    match: { source: mibee-nvr, type: storage.health }
    channels: [chat]
    cooldown: 5m
    escalate_after: 15m
    escalate_to: [critical]
```

## 4. Tuning advice

- **Cooldown/dedup keys**: Bell's cooldown key is `{rule}|{source_ref}` — the same camera's offline and freeze events never interfere with each other; that is exactly the point of `source_ref` = camera ID.
- **Escalation chain and recovery**: `resolved` events pierce every gate; if the "camera recovered" interruption is unwelcome, turn `notify_resolved` off on the corresponding rule (on by default for POST).
- **Burst volume**: the NVR side already rate-limits at 30 per minute; when `camera.motion`/`ai.detection` arrive in strings, the pipeline's aggregation and dedup windows are the main line of defense.
- **Verification**: `GET /api/v1/events?source=mibee-nvr` shows the ingest side, `GET /api/v1/deliveries?notification_id=` the channel side; the NVR's `GET /api/notifications/status` has send counters to reconcile against.
