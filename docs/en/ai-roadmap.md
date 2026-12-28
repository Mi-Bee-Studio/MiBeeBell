# AI capability matrix & safety design (ADR-036 repealed → v0.3 ruling: AI is never a gate)

[中文](../ai-roadmap.md) | **English**

> v0.3 ruling (owner 2026-12-28, option B; issue #123): return to the ADR-009/031 iron rule — **AI is never a gate**.
> AI only augments and assists; it **never** suppresses, merges, reprioritizes, or silences an event. ADR-036's AI pipeline
> intervention (suppress/aggregate/dispatch gates, shadow stats, `ai.gates` config, `ai_gate` SSE events,
> `bell_ai_gate_total` metric, high-risk settings block) is removed in v0.3.

## Overview: the layered AI capability matrix

| Layer | Capability | Intervention point | Risk level | Default | Status |
|---|---|---|---|---|---|
| Annotation (ADR-009/031/032) | summaries / severity downgrade hints / semantic tags / clustering hints | PreDispatch enrich | Low (no interception) | Off | ✅ shipped in v0.1 |
| rewrite | stylistic rewriting of notification bodies per channel / recipient | after Render, before delivery | Low (the original is kept in history) | Off | ✅ shipped (`ai.rewrite`; failures fall back to the template text) |
| correlate | multi-event root-cause correlation (event clusters + a one-line cause) | read-only query | Low | — | ✅ shipped (GET /ai/correlate; algorithmic clustering + optional LLM annotation) |
| nl-query | natural-language queries over alert history | read-only API | Low | — | ✅ shipped (POST /ai/query; the LLM only translates the filter and never touches the data) |
| vision-bridge | ingest MiBeeNvr AI detection results as tags | http_enrich preset | Low | Off | ✅ Bell side ready (preset + contract doc integrations/vision.md; the NVR-side endpoint is implemented by the integrator per the contract) |

## Safety boundaries (hard constraints)

1. **AI is never a gate**: AI outputs (summaries, tags, downgrade hints, rewritten text, root-cause notes, query filters) only augment display or assist the operator; no AI output may drop, delay, merge, reprioritize, or silence an event.
2. **Off by default**: `ai.rewrite` and all analyzers default to off; with `ai.daily_budget=0` AI is fully off and the pipeline behaves exactly as without AI.
3. **Degradation never loses alerts**: analyzer timeout/failure/breaker-open only loses augmentation; every degradation is marked in the `ai_degraded` event tag, the notification `AIStatus`, and `GET /api/v1/ai/status`, and emits the `ai.analyzer_degraded` self-alert.
4. **Read-only & budgeted**: L2 cloud models are bound by daily budget, cache and breaker; nl-query only translates filters and the model never touches alert content; correlate is read-only; rewrite keeps the original forever.

## Delivered

- ✅ v0.1: annotation layer (L1 local decision model / L2 OpenAI-compatible) and the enrich gate;
- ✅ v0.2.x: rewrite / correlate / nl-query / vision-bridge all shipped;
- ✅ v0.3 (#123): ADR-036 AI pipeline intervention removed (code, config, API, SSE, metrics, UI and docs);
- ✅ #31 rule expressions, #89 multi-turn nl-query and cross-source correlate, #68 per-channel rewrite styles all delivered.
