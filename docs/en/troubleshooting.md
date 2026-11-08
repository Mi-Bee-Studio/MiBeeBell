# Troubleshooting Guide
[中文](../troubleshooting.md) | **English**

> Locate problems by symptom. The quick version is in [user-guide.md](user-guide.md) §10; this guide is the expanded one: every entry includes cause analysis and how to verify.
> Universal first step: `curl -s http://<bell>:9080/healthz` (liveness) + `journalctl -u mibee-bell -n 100` (logs — look for `level=ERROR`).

## 1. Ingest side: events not arriving

**Symptom**: the sender gets 404 / 429 / 202 but nothing shows up in the notification center.

| Response | Meaning | Fix |
|---|---|---|
| `404` | Token does not exist (typo/deleted/wrong instance) | Check the token value under Settings → Ingest & tokens; deleting a token revokes it instantly (404 is by design) |
| `429 rate_limited` | The token tripped the rate limit (burst 120, sustained 5/s) | Back off and retry on the sender (honor `Retry-After`); persistent saturation means abnormal send volume — investigate the source first |
| `202` but no event | The event reached the bus but the pipeline misbehaved | Look for `pipeline panic` in the logs (a panic degrades to direct delivery and audits `pipeline_degraded`); confirm the time window of your `?limit=` query |
| Connection refused | Service not running / wrong port | `healthz` + `ss -tlnp \| grep 9080` |

When a compat endpoint (alertmanager/pagerduty/grafana/simple/bark) returns 404, first check that its switch under **Settings → Ingest & tokens** is on (restart after saving to apply).

## 2. Pipeline side: events arrive but nothing notifies

Walk the gates in pipeline order (every gate has logs and metrics):

1. **No rule matched**: confirm on the Rules page that a matching rule exists and its switch is on; check the rule's match conditions (source/type/severity/tags) against the event's actual fields — the event's source comes from the **default source bound to the ingest token**, not from what you wrote in the payload;
2. **Silence window**: look for the silence banner in the notification center; recovery events (resolved) are unaffected by silences, but fault events inside a window are stored marked silenced and not notified;
3. **Sustained N points (L0)**: warning and below need ≥3 points on the same dedup key within a 10-minute window (error/critical pass straight through). For low-frequency probe-like sources, set the rule's sustained points to 1;
4. **Dedup/cooldown**: repeats inside the window only update, never re-send — "I never got the second one" is usually noise reduction working, not a fault. The exception is a **re-opened after recovery**: it is not swallowed, but deferred until the cooldown window ends (log `deferred re-opening delivered`; a same-key recovery in between cancels it, log `cancelled by resolve`), so such notifications can arrive up to one cooldown window after the event;
5. **AI pipeline intervention** (if suppress/aggregate were ever enabled): check the per-gate counters in the `gates` section of `GET /api/v1/ai/status`; in shadow mode counters are recorded but nothing takes effect. Emergency recovery = turn the intervention master switch off in settings.

## 3. Channel side: notification exists but was not delivered

- **Delivery breakdown**: open the notification and read each channel's failure reason (timeout/4xx/5xx);
- **Channel health**: the health dot + 24h stats on the Channels page; a channel failing consecutively gets marked unhealthy;
- **Common root causes**:
  - Wrong/expired webhook URL (Feishu/WeCom/DingTalk robot webhooks have expiry and permission rules);
  - No outbound network (server without internet, firewall, DNS) — the channel test button reproduces it immediately;
  - Channel rate limit tripped (WeCom 20/min etc.; the dispatcher paces sends with a token bucket per the channel's self-reported rate limit — on a 4xx read the channel's response body);
  - Wrong proxy configuration (the per-channel proxy field);
- **Retry semantics**: a failed dispatch retries with exponential backoff and then lands as `failed` — **it never re-sends forever**; later events trigger fresh deliveries.

## 4. Login and sessions

- **403 setup_required**: fresh install with no password set — open the web home page and set one as guided, or use the CLI `hash-password`;
- **401 bad_credentials loop**: double-check the password; **5 consecutive failures trigger a 15-minute lockout (even the correct password is rejected)** — stop any auto-retry script and wait out the lockout;
- **Everyone logged out after a password change**: by design (the JWT signing key rotates hot); just log in again with the new password;
- **Passwordless via the fnOS desktop but a password when connecting directly**: gateway identity forwarding only works through the fnOS entry; the direct port is a separate auth path and needs the local password.

## 5. SSE / live updates frozen

- The "Live" badge at the top-right of the notification list graying out = SSE disconnected: check whether the reverse proxy buffers the event stream (add `proxy_buffering off;` to nginx, or have the backend respond with `X-Accel-Buffering: off`); when WebSocket/EventSource passes through a gateway, confirm it does not cut long-lived connections;
- Reconnection resumes automatically carrying `Last-Event-ID`; the server keeps a 512-entry ring buffer — for an outage longer than the buffer window, refresh the page to pull the full set.

## 6. AI layer

- **Summaries gone / notifications missing AI annotations**: Settings → AI & budget → the AI runtime health card: `state` is `breaker_open` (tripped) or the budget is exhausted (`tier2_used_today` = `daily_budget`); the alerts themselves are unaffected (the three iron rules);
- **Budget reset**: the daily budget resets on the natural day; raising the budget takes effect immediately (and survives restarts);
- **Is the embedded local model (L1) calling external services?** No — it is compiled into the binary and infers in-process; if you suspect an outbound call, check `last_error` of `decision/embedded` under `analyzers` (it should be empty).

## 7. Performance and storage

- **Disk filling too fast**: retention (events 30d / notifications 90d / deliveries 30d) prunes day by day; shrinking the values under "System & retention" takes effect immediately (cleanup advances night by night, never one big delete);
- **SQLite getting slow**: confirm WAL is in effect (a `mibee-bell.db-wal` file exists in the data directory); at hundreds of entries per day you are nowhere near the bottleneck (design headroom in architecture.md §5);
- **Memory above expectations**: the eventbus/dispatch queues are bounded (drop-oldest when full), and resident memory should stay < 100MB; if it keeps climbing, open an issue with a `metrics` snapshot attached.

## 8. Cluster (mesh)

- **A node did not join**: check the `mesh.peers` addresses and keys; the claim protocol needs bidirectional reachability between nodes (including the dead man's switch port);
- **Duplicate deliveries**: the all-active mesh makes delivery mutually exclusive per dedup-key lease, so a given key's notification is sent from exactly one node — duplicates mean the two nodes' DBs have diverged (after a network partition, rejoining fully re-syncs; watch member state on `GET /api/v1/mesh`).
