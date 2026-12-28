# Pipeline design: four gates + the L0 algorithm layer (v0.1 design draft, for review)

[中文](../pipeline.md) | **English**

> The pipeline is MiBeeBell's core differentiator (a head-on contrast with ntfy/Gotify's "no pipeline"; see survey §8.8).
> Design principle: **pure functions + explicit state throughout**, table-drivable tests; state depends only on SQLite and in-memory windows.

## 1. Event normalization (before entering the pipeline)

Every ingest source produces a uniform `model.Event` (fields in [data-model.md](data-model.md) §2). The rules:

- `dedup_key` defaults to `source + "/" + type + "/" + source_ref`; Alertmanager events take their `groupKey`.
- `severity ∈ {info, warning, error, critical}`; the mapping table is built into each ingest adapter (e.g. NVR `health.lost → error`).
- `resolved` events: identified solely by the event's explicit recovery marker (payload `"resolved": true` → event `resolved_at` set), never by severity or a type suffix; Alertmanager `status=resolved`, Grafana `state=ok/resolved`, PagerDuty `event_action=resolve` and NVR `health.restored` decoders all set it. A recovery pairs with the newest firing notification by `dedup_key` (inheriting its rule and original severity) and, **before any rule lookup**, unconditionally clears the dedup window and cancels escalation timers and held cooldown re-openings; even an info-severity recovery that does not match a `severity_gte: error` rule still cleans up and delivers the all-clear through the paired rule.

### 1.1 Rule matcher (match + condition expression)

Every rule (and every silence) uses the same `match` selector: `source` / `type` / `severity_gte` / `tags` (subset match, all exact equality, empty = any) **plus one optional `expr` condition expression**; dimensions combine with AND:

```
zone = lab and severity >= warning
(source = mibee-nvr or source = mibee-steward) and zone not in (prod, dmz)
type =~ "health\..*" and not camera_name = 前院
disk_pct > 90
```

Syntax essentials (parser in `internal/rule/expr.go`, covered by table-driven tests):

- Logic: `and` / `or` / `not` (case-insensitive; `&&` `||` `!` also accepted), parenthesized grouping; `not` binds tightest, `and` next;
- Fields: a bare word is a tag name (`zone`, `camera_name`; the `tags.<key>` form is also accepted to reference a tag whose name collides with a reserved word); reserved fields `source` / `type` / `severity` / `source_ref` (alias `ref`) / `title` / `body`;
- Operators: `=` `==` `!=` exact equality; `=~` `!~` regex (RE2, **full match**, i.e. auto-anchored `^…$`); `> >= < <=` compares `severity` by level (info < warning < error < critical) and other fields numerically (the comparison is always false when the event value is not a number); `in (a, b)` / `not in (a, b)` set membership;
- Values: bare words or single/double-quoted strings (`\"` `\'` `\\` escapes; any other `\x` is kept verbatim so regexes can be written); **a missing tag reads as the empty string** (same semantics as Prometheus/Alertmanager: `floor = ""` tests for "no such tag");
- Limits: length ≤ 2000 characters, nesting (parentheses + negation) ≤ 32 levels; `severity` values and regexes are **compiled and validated at save time** (API 400, `bad_expr` error code + character-level position), **never panic during evaluation**; pre-existing invalid expressions (e.g. written straight to the DB, bypassing the API) **fail closed** — the rule does not match, the silence does not take effect; better one notification too few than a misrouted one.

Mixed-version compatibility (mesh rolling upgrades / an older build reading a newer DB): a selector carrying an expression is serialized with the reserved key `__bell_expr__` appended to `tags`. Old versions (which do not know `expr`) treat it as a tag that can never be satisfied → the selector fails closed (this protects silences in particular: an "expression silence" is never misread as a "match-all silence"); the current version strips the key automatically on read/write, and the UI never displays it.


## 2. The four gates (fixed order)

### 2.1 Silence — runs first

Events inside a maintenance window are simply stored, marked `silenced`, and produce no notification.

| Dimension | Design |
|---|---|
| Matcher | `match` (source/type/tags subset match + optional `expr` condition expression, same syntax as rules, see §1.1) + a time window (`starts_at`~`ends_at`, or a cron-expression recurring window, e.g. `0 2 * * *` for 2–3 AM every night) |
| Creation paths | REST API (one-click silence: generates a 1h silence by `dedup_key`), web UI, notification button (v0.2) |
| Recovery events pass through | `resolved` events are **unaffected by silences** (recoveries must stay visible, otherwise a wave of false alarms appears when the silence ends) |

### 2.2 Dedup

Events with the same `dedup_key` inside the window are merged into **one** notification whose body appends `×N 次`; the first is sent immediately (low latency). Summary re-sends (`dedup_mode: first|summary|both`) are **not implemented**; behavior is currently always `first` (the measured v0.1 semantics).

- The window defaults to 60s (rule-overridable); window state lives in memory (a process restart loses it = at most one extra notification sent, acceptable, not persisted).
- The aggregate count lands in `events.dedup_count`, so the UI can show "this camera went offline 12 times within 1 hour".
- **A recovery event closes the current occurrence**: a `resolved` on the same dedup key clears that key's merge window on arrival — in "fault → recovery → fault again", the second fault is a **new occurrence**, not a duplicate, and is never swallowed by merging even when all three fall inside the 60s window (it then proceeds to cooldown evaluation as usual, see §2.3).

### 2.3 Cooldown

An anti-flap window per `(rule × source × source_ref)`: repeated events inside the window **only update the counter, never re-send** (the difference from dedup: cooldown acts on "recurrences after a notification has already been sent"; the window defaults to 5m, the same semantics as NVR `health.alerts.cooldown=5m` and Steward `notification_rules.cooldown_minutes`).

- In-process accounting is exact per `(rule × source × source_ref)`: under one rule, **different devices/sources never suppress each other** (when one rule spans several teams, team A's first alert is not swallowed by an alert team B just sent; events without a `source_ref`, such as heartbeat timeouts, are distinguished by source — two sources going offline at the same time both get through);
- `last_triggered_at` lands in a rule-associated state table: **only anchors left by the previous process** remain in force after a restart (prevents restart floods); passes within the current process only update their own accounting and never hold back another source's first alert;
- Recovery events are **never cooled down** and pass immediately (consistent with the NVR/Steward precedent);
- **Cooldown suppresses repeats only, never swallows state changes** — an alert blocked inside the window is handled one of three ways by "the state the user last saw" (whether the latest notification for that dedup key was a fault or a recovery):

| User last saw | Meaning | Handling |
|---|---|---|
| Fault (firing) | The user already knows it is alerting → repeat | Discard (counter update only) |
| Never notified | Another alert type for the same subject under the same rule → flapping | Discard (anti-flap, as above) |
| **Resolved** | **Re-opened after recovery** — the user thinks it is fine, but it broke again | **Deferred and re-sent when the window ends** (not lost) |

Cooldown deferral implementation: the alert is parked in the `cooldown_deferrals` table (one row per dedup key, persistent, **never lost on restart**); a `resolved` on the same key arriving first → cancelled (the re-opening ended before it was ever shown); due items are scanned and delivered by a runner every 15s — before the re-send it **re-checks silences** (a maintenance window created during the deferral still applies), re-routes under the current rules, then passes the same post-cooldown gates and pre_dispatch as a live event — the identical path. Logs record `deferred re-opening delivered / cancelled / discarded`; the metric is `bell_cooldown_deferrals_total{outcome=deferred|delivered|cancelled|discarded}`. Typical scenario: a heartbeat source times out at 13:29 → recovers at 13:29:46 → times out again at 13:30:36 (less than 5 minutes after the first report) — the old version dropped this permanently via cooldown (the watchdog reported each outage exactly once, with no re-send), and the notification center's last line stayed at "heartbeat recovered"; now it is re-sent around 13:34 (first report + 5m).

### 2.4 Escalation

After an `error`-level notification is sent, if no paired `resolved` arrives within the rule-level `escalate_after` (**scheduled only when > 0; there is no global default**):

1. severity is raised to `critical`, and the original notification gets an "escalated" marker appended;
2. the `escalate_to` channel group is sent to additionally (paid channels are only allowed to appear here, see survey §5.3);
3. the escalation chain is at most 1 hop (v0.1 does not do multi-level escalation).

Implementation: an `escalations` table (`due_at`, `fired`, `cancelled`) + a single goroutine scanning every 30s; **the timer keeps running after a process restart** (together with the §2.3 cooldown deferral, these are the two pieces of persistent pipeline state). A paired `resolved` → `cancelled=1`.

**Recoveries must also reach the people an escalation woke up**: if the notification for the current occurrence of that dedup key was escalated (`escalate_to` was already paged), its recovery notification is **also delivered to `escalate_to`** in addition to the rule channels — otherwise the incident opened in PagerDuty/Opsgenie at escalation time never receives its closure (incident-type channels resolve/close by `dedup_key`; see [channels.md](channels.md) §4). For a non-escalated occurrence, the recovery goes only to the rule channels. The escalation re-send likewise carries the source-event context (dedup key / source / snapshot), so in mesh mode the delivery lease also applies to escalations.

## 3. The L0 algorithm layer (pure Go, always on)

> Positioning: "dynamic management" that depends on no model and no network. Fully built in for v0.1 (survey §4.11); every parameter is rule-level overridable.
> Architecture shape (ADR-028): **the four gates and the L0 algorithms uniformly implement the `pkg/bellapi.Processor` interface and sit on the Processor chain** — adding an algorithm = plugging in a new Processor, no core changes (see [extensibility.md](extensibility.md) §3).

| Algorithm | Position | Solves | v0.1 parameter defaults | Reused precedent |
|---|---|---|---|---|
| **Sustained-N filter** | Event counting | Glitch false positives (a single spiking sample does not notify) | N=3 (applies to `warning` and below only; `error`/`critical` are never filtered) | — |
| **EWMA dynamic baseline + rolling 3σ** | `ingest` tagging | Detects frequency spikes of similar events (a camera dropping offline 50 times in one night = a network problem, not 50 independent faults) | `alpha=0.3` (NVR `ema_alpha` semantics), window 24h | NVR `internal/config/config_ai.go` |
| **Signature similarity aggregation (simagg)** | dedup enhancement | 30 motion-detection alerts in 30 seconds → 1 (**a v0.1 acceptance criterion**) | Jaccard-style signature similarity over type + title tokens, threshold 0.85, window 60s, same `source_ref` only | — |
| **Common-cause grouping** | Before dispatch | One root cause (a switch losing power) deriving 30 device alerts → grouped into 1 "zone event" | 60s window, grouping key = `tags.zone` ∨ same `tags.upstream` | — |
| **Dependency suppression** | Before dispatch | NVR offline → suppress the derived alerts of all cameras beneath it | Dependency topology via `tags.depends_on`, must be declared explicitly (no auto-discovery in v0.1) | — |
| **Token bucket + daily budget** | dispatch | Channel rate limiting + bill protection for paid channels | Channels self-report their rate limit; `daily_budget` is required for paid channels only | — |

### Processing order overview

The Processor chain actually executed has three segments (`internal/pipeline/runner.go`; ADR-028: config can only append, never remove the built-in gates):

```mermaid
flowchart LR
    EV[Event] --> EWMA["ewma_tagger\n(EWMA tagging, pre-route)"]
    EWMA --> ROUTE{{Rule routing\nfirst match wins, lower priority value first}}
    ROUTE -- "no match: store only, no notification" --> DONE0[/events table/]
    ROUTE -- resolved --> RES[/Recovery pairing/]
    ROUTE --> SIL[silence]
    SIL --> L0["Sustained-N filter\n(warning and below, default N=3)"]
    L0 --> DEDUP[dedup]
    DEDUP --> COOL[cooldown]
    COOL --> AIG["ai_gate_suppress\n(ADR-036, off by default)"]
    AIG --> SIM["simagg similarity aggregation"]
    SIM --> CC["common_cause grouping"]
    CC --> DEP["dependency_suppress"]
    DEP --> ENR["enrich\n(AI summary/tagging, pass-through on failure)"]
    ENR --> AG["ai_gate_aggregate\n(ADR-036, off by default)"]
    AG --> DISP["dispatch\n(token-bucket rate limit + escalation pending)"]
    AG --> AIGD["ai_gate_dispatch\n(ADR-036, off by default)"]
    AIGD --> DISP
    DISP --> CH[[Channels]]
```

Key points (calibrated against the implementation where it differs from the early design draft):

- **The sustained-N filter (L0) sits after rule routing** (post-route, reading the rule's `persist_filter`), not at the head of the chain; `error`/`critical` always pass straight through, while `warning` and below must accumulate N points within a 10-minute window on the same dedup key to be let through;
- **silence is re-checked once after routing** (there is no silence pre-route; silence windows match with the rule's `match` syntax);
- **The three AI intervention gates (ADR-036)**: `suppress` at the tail of post-route, `aggregate`/`dispatch` at pre-dispatch — **all off by default**; before enabling them you must first run observation mode (shadow: counts and audit events only, no actual effect); when off, these three nodes are zero-overhead pass-throughs;
- EWMA tagging actually runs at the head of the chain (pre-route, marking anomalous frequency before routing), for the later gates and the UI to consume.

## 4. Degradation and self-healing

- A panic in any pipeline stage → recover → the event is sent straight to the default channel group in "pipeline-less mode" + the audit event `pipeline_degraded`.
- L1/L2 hang off the `enrich` Processor via the `pkg/bellapi.Analyzer` middle entry point: on AI failure / timeout / daily-budget breaker → fall straight back to the L0 template, **the event still goes out** (three iron rules: enhance only, never intercept, AI suggestions never raise severity).
- AI only ever downgrades severity, never upgrades; generated natural-language rules require human confirmation (they never take effect silently).
- The AI intervention gates (ADR-036) are independent of the enrich breaker: each action (suppress/aggregate/dispatch) has its own switch, shadow mode and statistics; an analyzer failure inside a gate is handled fail-open (the event passes), and gate health and counters are exposed live in the `gates` section of `GET /api/v1/ai/status` and on the data-flow graph nodes.

## 5. Test strategy (part of v0.1 acceptance)

- Table-driven unit tests for every gate (hit / miss / boundary windows).
- End-to-end load-test script (reusing the NVR `loadgen` idea): inject 30 same-source events in 30s → assert exactly 1 notification + a `×30` count.
- escalation: timers resume correctly after a simulated restart (killing the process).
