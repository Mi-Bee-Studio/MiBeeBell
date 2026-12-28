# AI capability matrix & safety design (ADR-036, ruled 2026-11-04)

[中文](../ai-roadmap.md) | **English**

> Owner ruling (2026-11-04): all four annotation-layer directions are planned for implementation; add the **controlled AI pipeline intervention** (high-risk) capability —
> amending the boundary of ADR-009 (see decisions.md ADR-035 for details). Every intervention point gets an independent switch, defaults to off,
> explicit risk warnings in the UI, shadow mode first, fail-open, and full-chain visibility.

## Overview: the layered AI capability matrix

| Layer | Capability | Intervention point | Risk level | Default | Status |
|---|---|---|---|---|---|
| Annotation (ADR-009/031/032) | summaries / severity downgrade hints / semantic tags / clustering hints | PreDispatch enrich | Low (no interception) | Off | ✅ shipped in v0.1 |
| **gate-suppress** | AI judges a false alarm → suppress the notification (recorded but not sent) | PostRoute | **High** (lost-notification risk) | **Off** | ✅ shipped (ADR-036 + the bell_ai_gate_total metric) |
| **gate-aggregate** | AI judges same-cause events → merge into one | PreDispatch | **High** (information-merging risk) | **Off** | ✅ shipped (ditto) |
| **gate-dispatch** | AI triage decides dispatch priority (critical fast lane / normal queuing) | PreDispatch | Medium (latency risk) | **Off** | ✅ shipped (ditto) |
| rewrite | stylistic rewriting of notification bodies per channel / recipient | after Render, before delivery | Low (the original is kept in history) | Off | ✅ shipped (`ai.rewrite`; failures fall back to the template text) |
| correlate | multi-event root-cause correlation (event clusters + a one-line cause) | read-only query | Low | — | ✅ shipped (GET /ai/correlate; algorithmic clustering + optional LLM annotation) |
| nl-query | natural-language queries over alert history | read-only API | Low | — | ✅ shipped (POST /ai/query; the LLM only translates the filter and never touches the data) |
| vision-bridge | ingest MiBeeNvr AI detection results as tags | http_enrich preset | Low | Off | ✅ Bell side ready (preset + contract doc integrations/vision.md; the NVR-side endpoint is implemented by the integrator per the contract) |

## Controlled pipeline intervention (AI Gates) — safety design (ADR-036)

Breaking the "AI never gates" iron rule takes five lines of defense — none can be missing:

1. **All off by default**: the three `ai.gates.*` switches ship as false; not writing them in the config = no intervention.
2. **Shadow mode first**: with `ai.gates.shadow=true` (default true) the AI still decides but **only records, never executes** —
   the settings page shows the comparison stats "the AI would have suppressed X / let through Y", and the owner looks at the data before deciding on real intervention.
3. **An independent switch per intervention point + red risk warnings in the UI**: the "AI pipeline intervention (HIGH RISK)" section of the settings page spells out the worst case next to every switch (suppress = lost notifications; aggregate = information merging; dispatch = non-critical latency).
4. **fail-open**: AI timeout / failure / open breaker / off → the gate automatically bypasses and lets the event through (reusing the runner's existing fail-open semantics; a gate can never turn into a silent black hole because of an AI fault).
5. **Full audit**: every gate decision (shadow included) emits an `ai_gate` SSE event + a Prometheus metric
   (`bell_ai_gate_total{action,decision,shadow}`), and the AI node of the data-flow graph shows it live
   (2D badge counts + tooltip details; 3D nodes colored by intervention state, pulsing at the decision instant).

### Config shape

```yaml
ai:
  gates:
    enabled: false      # master switch (when false, everything below is inert)
    shadow: true        # true = record decisions without executing (shadow mode)
    suppress: false     # AI judges a false alarm → suppress the notification
    aggregate: false    # AI judges same cause → merge
    dispatch: false     # AI triage → dispatch priority
    min_confidence: 0.8 # confidence floor for gate decisions (above the annotation layer's 0.7)
```

### How the decision is asked (reusing the L1 decision model's typed-question mechanism)

Each gate uses its own DecisionQuestion: criteria are `suppress` (clear false-alarm traits) / `aggregate` (same cause as events neighboring the dedup key) / `dispatch_now` (needs immediate delivery), MinConfidence 0.8; the tier-2 cloud steps in only when tier-1 confidence is insufficient and the budget allows.

## Delivered

- ~~v0.2.0: gate framework (the three intervention points suppress/aggregate/dispatch + shadow + audit + visualization + settings UI)~~ ✅
- ~~v0.2.x: rewrite / correlate / nl-query / vision-bridge~~ ✅ all shipped
- ✅ rule expressions that route conditionally on tags (#31, Match.Expr boolean language + hit preview)
- ✅ multi-turn follow-ups for nl-query and cross-source depends_on correlate (#89); per-channel rewrite styles (#88) — the former "later candidates" are all delivered; this document carries no forward-looking items.
- Acceptance bar: with everything off, behavior is identical to v0.1.2 (pinned by regression tests); with any gate enabled, shadow statistics are visible; fail-open injection drills (kill the analyzer service, notifications still go out) — all verified in real tests (shadow-mode E2E on a real box + DNS-failure degradation).
