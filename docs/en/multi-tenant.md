# Multi-instance and federation collaboration guide (v0.3 plan A: single admin + multi-instance / federation M1)

[中文](../multi-tenant.md) | **English**

> One Bell instance serves multiple teams: each team gets its own ingest token, its own routing domain, and optionally its own notification language.
> The isolation boundary is `source` — events, silences, rule matching and escalation chains are all scoped by source.

## Five onboarding steps (once per team)

1. **Create an ingest token**: admin API `POST /api/v1/ingest-tokens` (or the "Ingest tokens" settings page) —
   `name` = team name, `default_source` = `mibee-<team>` (**lowercase with hyphens, mibee- prefix**).
   The token takes effect immediately; hand it to that team's senders.
2. **Wire up the senders**: POST `/hook/<token>`; the envelope is documented in
   [ingest-guide.md](ingest-guide.md). Teams wanting non-Chinese notifications include `"lang": "en-US"` in the envelope.
3. **Create channels** (if the team wants its own): channel names `<type>-<owner>` (e.g. `feishu-ops`,
   `ntfy-infra`). When multiple teams share one notification group, **do not create a new channel** — reuse the existing one.
4. **Create routing rules**: rule names `<team>-<purpose>`, with `match.source` binding the team;
   when language isolation is needed, the sender carries lang itself (rules do not manage language).
5. **Acceptance**: send one real event → visible in notification history + delivered to the channel (deliveries audit).

## Routing priority conventions (smaller number matches first)

| Band | Purpose | Example |
|---|---|---|
| 40 | System self-alerts (Bell itself) | `bell-self-alert` |
| 50–90 | Team fine-grained rules (narrowed by type/tags) | `steward-device-lost-flap` |
| 100 | Team default rule (gathers all of the team's events by source) | `<team>-default` |
| 200 | Global catch-all (traffic that matches no rule at all) | `feishu-default` |

- **Specific beats broad**: the narrower the `match`, the smaller the priority value, ensuring fine-grained rules are not shadowed by team defaults or the catch-all.
- A single event **picks exactly one** rule (best match) — for dual delivery, put multiple channels in one rule's `channels`.
- A catch-all rule **must exist** (otherwise unmatched events are dropped silently — this is by design; the catch-all rule is an ops responsibility).

### Condition expressions (routing across team dimensions)

`match.expr` lets one rule gather across sources by tags/severity (syntax in [pipeline.md](pipeline.md) §1.1). Typical multi-team usage:

```yaml
- name: lab-all-teams        # both teams' lab-zone severe alerts go to one on-call rule (priority 50 < each team's default 100)
  match: { expr: "zone = lab and severity >= error and source in (mibee-nvr, mibee-steward)" }
  channels: [feishu-lab-duty]
  priority: 50
- name: nonprod-quiet        # non-prod info bothers nobody: a silence, not a rule
  # → create a silence with match.expr = "zone in (lab, dev) and severity <= info"
```

Essentials: expression rules must **narrow explicitly** (list the teams in `source in (...)`; never span everything with no source condition); before saving, use the rules page's "Hit preview" to verify what the rule takes over (it shows how many events it takes over from which team default rules); cooldown is accounted per "rule × source × device", so a cross-team rule never lets team A's devices suppress team B's first report.

## Gate parameter conventions

| Parameter | Recommended | Notes |
|---|---|---|
| `cooldown_seconds` | 300 fine-grained / 600 default | Anchored at the rule level; survives restarts (persisted last_triggered_at) |
| `dedup_seconds` | 60 | Repeats of one dedup_key inside the window merge into a single ×N notification |
| `persist_filter` | 1 | **warning and below** must hold for N consecutive points before passing; error/critical bypass this gate. Default 1 (notify on first); raise it explicitly for sustained-N debouncing |
| `notify_resolved` | 1 | firing/resolved with the same dedup_key auto-pair into one closed incident |

## Naming conventions summary

- source: `mibee-<team>` (in-ecosystem) / `<org>-<team>` (external)
- Rules: `<team>-<purpose>`
- Channels: `<type>-<owner>`
- Silences: keep them short-windowed per zone/source; avoid long global silences that mask other teams' alerts

## Ops notes

- Rule/channel/token changes via the admin API or Web UI take effect immediately (no restart); editing the DB directly requires a restart.
- Each team's token can be revoked independently (deleting the token cuts off its inflow), without affecting other teams.
- Filter notification history by source for a single team's view (`GET /api/v1/events?source=`).

## Multi-Bell federation: aggregator setup (federation M0, 2026-11-09)

When the home NAS, the office rack and the parents' Raspberry Pi each run their own
Bell, an aggregator (hub) collects every member station's alerts: members forward
**events that already notified** — the aggregator side needs **zero changes and zero
new protocol**, it is a plain webhook ingest, and every multi-team by-source
convention applies as-is.

**Aggregator (one-time)**

1. Create an ingest token (Settings → Ingest tokens) with `default_source=bell-<site>`
   (e.g. `bell-home`) — everything the member reports lands under that source and
   routes/silences/subscriptions scope by it;
2. Create a routing rule: match `source=bell-home` → the central duty channel (one
   per member, or a single `severity_gte=error` merge rule);
3. (Recommended) a heartbeat timeout on each member token: no forwarding for 30
   minutes → `heartbeat.timeout`.

**Member station (one channel + one rule)**

1. Create a channel of type "Bell federation forward" (`bell-forward`): the
   aggregator ingest URL `http://<hub>:9080/hook/<token>` and the site
   name `site=home`; optional filtering uses the rule selector syntax
   (`source`/`type`/`severity_gte`/`tags`/`expr`; everything empty = forward all);
2. Route "what must be reported" to it with a rule (e.g. `severity_gte=error` → `fwd-hub`).

**Semantics (docs/en/p2-design.md §2, owner-adopted)**

- What forwards is the **event after notification**: dedup/cooldown/silence already
  ran at the member; the hub does not re-throttle;
- `dedup_key` carries a site prefix (`home/<original key>`): cross-site keys never
  collide and recoveries still pair;
- Recoveries (resolved) forward with their fault;
- **Anti-loop**: events whose source starts with `bell-` (another Bell's forward)
  are never re-forwarded — do not route `bell-*` sources back into a bell-forward
  channel on the hub;
- Gates are not shared across sites; the hub's own rules/silences apply
  independently ("duplicate notifications over silence").

## Multi-Bell federation: aggregator setup (federation M0, 2026-11-09)

When the home NAS, the office rack and the parents' Raspberry Pi each run their own
Bell, an aggregator (hub) collects every member station's alerts: members forward
**events that already notified** — the aggregator side needs **zero changes and zero
new protocol**, it is a plain webhook ingest, and every multi-team by-source
convention applies as-is.

**Aggregator (one-time)**

1. Create an ingest token (Settings → Ingest tokens) with `default_source=bell-<site>`
   (e.g. `bell-home`) — everything the member reports lands under that source and
   routes/silences/subscriptions scope by it;
2. Create a routing rule: match `source=bell-home` → the central duty channel (one
   per member, or a single `severity_gte=error` merge rule);
3. (Recommended) a heartbeat timeout on each member token: no forwarding for 30
   minutes → `heartbeat.timeout`.

**Member station (one channel + one rule)**

1. Create a channel of type "Bell federation forward" (`bell-forward`): the
   aggregator ingest URL `http://<hub>:9080/hook/<token>` and the site
   name `site=home`; optional filtering uses the rule selector syntax
   (`source`/`type`/`severity_gte`/`tags`/`expr`; everything empty = forward all);
2. Route "what must be reported" to it with a rule (e.g. `severity_gte=error` → `fwd-hub`).

**Semantics (docs/en/p2-design.md §2, owner-adopted)**

- What forwards is the **event after notification**: dedup/cooldown/silence already
  ran at the member; the hub does not re-throttle;
- `dedup_key` carries a site prefix (`home/<original key>`): cross-site keys never
  collide and recoveries still pair;
- Recoveries (resolved) forward with their fault;
- **Anti-loop**: events whose source starts with `bell-` (another Bell's forward)
  are never re-forwarded — do not route `bell-*` sources back into a bell-forward
  channel on the hub;
- Gates are not shared across sites; the hub's own rules/silences apply
  independently ("duplicate notifications over silence").

## Cross-site silence push (federation M1, 2026-11-10)

The aggregator can push one maintenance window to every member site in one
click ("network upgrade — nobody screams"). A cross-domain silence is a
high-trust operation (the hub's mistake would mute somebody else's alerts),
so **both sides must configure it explicitly**:

**Member station (accept side, off by default)** — `bell.yaml`:

```yaml
federation:
  accept:
    enabled: true            # off = endpoint answers 404, the surface does not exist
    token: "<shared token>"  # presented by the aggregator
    allowed_origins: [center] # only these sites may push (by aggregator origin name)
    max_duration_hours: 24    # cap on pushed window length (blast-radius limiter)
    allow_recurring: false    # daily cron windows have no end and would bypass the cap: rejected unless explicitly enabled
```

**Aggregator (push side)** — `bell.yaml`:

```yaml
federation:
  origin: center             # the name member allow-lists know (default = hostname)
  sites:
    - name: home
      url: https://bell-home.local:9080   # https required; plain-LAN labs may set allow_insecure: true
      token: "<member's accept.token>"
```

Usage: tick "Push to sites" when creating a window in the silence manager
(or `federate:true` via API) — the save pushes asynchronously, and deleting
the window propagates the deletion. The notification center's "Federation
sites" card shows each site's last push outcome (ok/failed + time) and
forwarding liveness (24h count, last report); clicking a site filters by it.
Pushed rows carry a `federation/<origin>` marker on the member — the hub can
only retract rows it created, never a member's local window.

The aggregator's "Federation sites" card (push status + forwarding liveness,
click a site to filter by it):

![Federation sites](../images/fed-sites.webp)

The "Push to sites" toggle in the silence manager (shown on aggregators only):

![Cross-site push](../images/silence-federate.webp)

## Multi-instance federation topology (plan A, #132)

- **Member stations** (one per department/site): standalone Bell with its own SQLite/mesh/admin; configure `federation.origin`, `federation.accept.{enabled,token,allowed_origins,allow_recurring,max_duration_s}`.
- **Aggregator station**: `federation.origin: hq` + `federation.sites` entries; add a `bell-forward` channel per member to forward events as `bell-<site>` sources; M1 pushes silences via `POST /api/ingest/federation/silence` (origin-checked delete; cross-origin 403; recurring only when explicitly allowed).
- **Isolation**: members stay fully autonomous; the aggregator can only push origin-stamped silence windows with token + origin allow-list + duration cap; `GET /api/v1/federation/sites` and FederationCard show per-site push status and 24h forwarding liveness (live over SSE `federation`).
- **Deployment ladder**: personal (single binary SQLite) → SME (single instance, multiple sources) → enterprise multi-site (per-department instances + aggregator + scalability roadmap).
- **Plan B seam (no RBAC implemented in v0.3)**: `auth.Principal{Name,Scope}` carried in request context (always admin/full today; CLI/MCP actor labels audited); `silences.created_by` and structured MCP audit logs already carry actor context.
