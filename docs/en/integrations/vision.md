# MiBeeNvr Vision bridge (AI detection-result tagging)

[中文](../../integrations/vision.md) | **English**

> ai-roadmap v0.2.x `vision-bridge`. The Bell side is ready: any HTTP service that
> speaks Bell's tagging contract (http_enrich) can inject AI detection results
> (person/vehicle classes, confidence, ...) into notifications as tags — this
> document doubles as the integration spec for that contract.

## Architecture (loose coupling; the two sides evolve independently)

```
MiBeeNvr (event source)            your tagging service            MiBeeBell
  │ alert event ──webhook ingest─────────────────────────────────▶ │
  │                                                                │ pre_dispatch:
  │                                ◀── POST event JSON ─────────── │ http_enrich
  │ (NVR/Vision detection)          ── {"tags":{...}} return ───▶  │ tags merged into the notification
```

- Bell **does not see** the NVR's internal APIs: the tagging service is a standalone HTTP endpoint (it can be a small adapter shipped on the NVR side, or any service you write yourself); it decides how to fetch detection results — querying the NVR, querying frames, querying a cache all work.
- Zero code on the Bell side: Settings → AI & budget → HTTP tagging services → "New from preset", pick `MiBeeNvr AI detection tagger`, then fill in your endpoint URL and credentials.

## Tagging contract (same as http_enrich, the ADR-028 runtime hookup axis)

**Request** (Bell → your service, POST, event envelope):

```json
{
  "source": "mibee-nvr",
  "source_ref": "cam-01",
  "type": "motion.person",
  "severity": "warning",
  "title": "Living room motion detection: person",
  "body": "…",
  "dedup_key": "mibee-nvr/motion.person/cam-01",
  "tags": { }
}
```

**Response** (your service → Bell, `200` + JSON, within the configured timeout seconds):

```json
{
  "tags": {
    "vision_class": "person",
    "vision_confidence": "0.92",
    "vision_snapshot": "https://…/frame.jpg"
  },
  "summary": "AI verdict: 1 person, confidence 0.92"
}
```

- `tags` are merged into the event's tags key by key (visible in notification bodies and rule matching); `summary` is optional
  and, when present, is displayed first as the AI summary.
- Non-200 / timeout / invalid JSON = that tagging pass is silently skipped (**a failed annotation never blocks the notification**,
  consistent with ADR-009).
- Authentication is yours to define (e.g. an `Authorization: Bearer <token>` header), configured in the service's
  headers — **credentials live only in your local Bell**.

## NVR-side implementation advice (for the NVR/integrator)

1. Expose `POST /api/bell/enrich` (path of your choice): receive the event JSON, look up the
   detection result at that point in time by `source_ref` (the camera id), and map it to the response above.
2. The detection data source is unrestricted: MiBee Vision's structured events, an NVR-side
   snapshot + classifier, or third-party CPAI all work — the contract constrains only the HTTP shape.
3. Keep the response fast (recommended <2s): tagging runs synchronously in the pre_dispatch
   stage; a timeout skips it.

## Example rule usage

With tagging in place, rules can route on tags — for example, "AI says person with confidence
≥0.9 → Feishu fast lane": match the rule on type `motion.person` and pick Feishu as the
channel; the advanced form (routing on tag conditions) arrives with the rule expressions in
the v0.3 roadmap.
