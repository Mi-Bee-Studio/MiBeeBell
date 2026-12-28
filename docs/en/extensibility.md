# Extensibility architecture: the hookup model for channels / algorithms / AI (ADR-028)

[中文](../extensibility.md) | **English**

> Design goal (owner requirement, 2026-10-23): **a flexible functional architecture — adding a notification channel, adding an algorithm, or hooking up AI all go through "hookup", never "core changes"**.
> The means: three compile-time plugin axes (Channel / Processor / Analyzer; init() self-registration + config enablement) plus one runtime axis (HTTP hookup, compile-free).

## 1. Extension matrix (whatever you want to add, and how)

| I want to hook up… | How | Compile needed? | Version |
|---|---|---|---|
| A new notification channel (e.g. WxPusher, Feishu app messages) | Channel plugin: new package under `internal/channel/<name>/` + init() registration + a DB config entry | ✅ (Go package) | v0.1 |
| A new algorithm / pipeline stage (custom debounce, custom suppression) | Processor plugin: implement the interface + register; config declares the mount point and order | ✅ | v0.1 (interface finalized with M3) |
| AI capability (summarization / false-alarm classification / semantic clustering) | Analyzer hookup: L2 works via the OpenAI-compatible `ai.providers` config alone; L1 registers at compile time | L2 compile-free / L1 compile | L2: v0.3; interface reserved in v0.1 |
| An external service joining event processing (self-built tagging service) | `http_enrich` processor: POST the event → returns tags/summary (compile-free) | ❌ | v0.2 (implemented in M9) |
| Forwarding to any HTTP target | `webhook` channel (compile-free, config-only) | ❌ | v0.1 |

## 2. Axis 1: Channel (channel plugins) — covered in detail in [channels.md](channels.md)

```go
type Channel interface {
    Name() string
    Send(ctx context.Context, msg RenderedMessage) error  // retry/rate-limit/audit all live in dispatch; adapters stay dumb
    RateLimit() (burst int, window time.Duration)
}
func Register(typeName string, f Factory)   // self-registers from init(); enabled via the DB channels table config
```

## 3. Axis 2: Processor (algorithm / pipeline-stage plugins)

**The four gates (silence/dedup/cooldown/escalation) and the L0 algorithms are themselves Processors** — the core carries no stage "hard-wired into the pipeline"; everything is a plugin on the chain. This is how "algorithms can be added by hookup" is realized:

```go
// internal/pipeline/processor.go
type Stage int
const (
    StagePreRoute    Stage = iota // before route matching (normalization, sustained-N filter, EWMA tagging)
    StagePostRoute                // after a rule matches (silence, dedup, cooldown)
    StagePreDispatch              // before rendering (common-cause grouping, dependency suppression, the Analyzer hook point)
)

type Processor interface {
    Name() string
    Stage() Stage
    // Returns a Decision steering the chain; ev may be modified in place (visible downstream when Modified=true)
    Process(ctx context.Context, ev *Event, st *PipelineState) (Decision, error)
}

type Decision struct {
    Drop     bool   // silence/suppression: the event is stored but not notified
    Notify   bool   // pass through immediately (the fast path for resolved events)
    Modified bool   // ev was modified (counters, severity tagging, ...)
    Reason   string // audit reason (lands in deliveries.skipped / the event log)
}

func RegisterProcessor(p Processor)  // self-registers from init()
```

Enablement and ordering (config; the default is the built-in order, third-party entries may be added or removed):

```yaml
pipeline:
  processors:
    pre_route:    [normalize, persist_filter, ewma_tagger]
    post_route:   [silence, dedup, cooldown]
    pre_dispatch: [common_cause, dependency_suppress, enrich]   # enrich = the Analyzer hook point
```

Constraints (review may tighten them):

- Processors share **no mutable state** between them; they interact only through `PipelineState` (a windowed query interface for the current event: `RecentEvents(dedup_key, window)`, `RuleState(ruleID)`) — guaranteeing behavior that is predictable and unit-testable under any ordering combination.
- A third-party Processor failing = that plugin is skipped + an audit event, **the chain continues** (the same "enhance, never gate" philosophy as AI).
- The order-sensitive built-in four gates are fixed by default; config only allows **appending** to the default chain — deleting the built-in four gates is not allowed (guarding against a misconfiguration that silently disables silence).

## 4. Axis 3: Analyzer (the mid-pipeline AI entry, one unified L1/L2 interface)

> Where it sits: called in registration order inside the `enrich` Processor at `StagePreDispatch` (and only when compute/budget allow). **AI never gates** (ADR-009): an Analyzer has no right to return Drop/Notify; it can only "stick things onto" the event.

```go
// internal/ai/analyzer.go
type Analyzer interface {
    Name() string
    Tier() int                                  // 1 = local model (ONNX/Ollama), 2 = cloud LLM
    Analyze(ctx context.Context, ev *Event) (Enrichment, error)
}

type Enrichment struct {
    Summary      string            // "person lingering in the front yard for 40 seconds at 23:14" (preferred over the plain-language template when rendering)
    SeverityHint string            // downgrade only, never upgrade (ADR-009; the UI marks AI-suggested critical→warning as needing human confirmation)
    Tags         map[string]string // semantic tags ("light/shadow false alarm", "3rd in the same cluster")
    ClusterHint  string            // semantic clustering hint (a reference for enhanced dedup, not enforced)
}
```
**M10 has landed (L2)**: `ai.providers` takes OpenAI-compatible endpoints (DeepSeek/Qwen/OpenAI/remote Ollama); the built-in `openai_compat` Analyzer (internal/ai) is enabled on demand; api_key supports `enc:` ciphertext (decrypted the same way as M7). The five mechanisms from research §6.5 are implemented inside the enrich Processor, transparent to the Analyzer; current status:

| Mechanism | Status | Implementation |
|---|---|---|
| Tiered funnel triggering | ✅ (structural) | The four gates + L0 sit early in the chain; only events that clear the gates reach the AI (the 1–5% target is guaranteed by the pipeline's front stages) |
| Cluster-level batch inference | ✅ (simplified) | The request unit = one dedup cluster (dedup_count goes into the prompt; same-cluster events were already merged upstream by the gates) |
| Semantic cache | ✅ (v1 key cache) | Conclusions cached by dedup_key (default type+source_ref) with a TTL for reuse; embedding-level nearest-neighbor cache waits for L1 |
| Daily budget circuit breaker | ✅ | `ai.daily_budget` (default 100) counts per UTC day; hitting the cap emits `mibee-bell/ai.budget_exhausted` into the pipeline (add a rule to receive the notification) |
| Feedback-loop tuning | ⏳ v1.0 | The feedback API is in place (M8); L0 parameter write-back is not done yet |

The three iron rules, in force: off by default (no providers = pure L0), AI only tags and never gates (enrich has no right to Drop/Notify), a 2s timeout degrades straight to the L0 template; severity_hint is downgrade-only (ADR-009, the original value recorded in the `ai_severity_from` tag). Metrics: `bell_ai_calls_total{analyzer,result=ok|error|cache_hit|budget_skipped}`. L1 (local ONNX/Ollama HTTP) remains reserved for compile-time registration.
L2 hookup is zero-compile: point `ai.providers` at an OpenAI-compatible endpoint (DeepSeek/Qwen/OpenAI/remote Ollama) and the built-in `openai_compat` Analyzer is enabled on demand; L1 (local ONNX/Ollama HTTP) registers at compile time and is enabled via config. The daily budget circuit breaker / semantic cache / cluster-level batching (the five mechanisms from research §6.5) are implemented inside the enrich Processor, transparent to the Analyzer.

## 5. The runtime axis: HTTP hookup (compile-free)

1. The `webhook` channel (v0.1): any HTTP target as a channel.
2. The `http_enrich` processor (implemented in M9, ADR-028): `POST {url}` the event → `200 {"tags":{...},"summary":"..."}` and the external tagging/summary is done (default 10s timeout, skip-on-failure fail-open, configurable auth headers; tags are appended without overwriting the event's original values, the summary is prepended to the body) — an external "algorithm microservice" written in any language can join the pipeline. Configure and go:

```yaml
enrich:
  - name: cmdb
    url: http://steward:8080/api/enrich
    headers:
      Authorization: "Bearer ..."
    timeout_seconds: 5        # default 10, cap 30
    stage: pre_dispatch       # default; pre_route/post_route are optional
    # disabled: true          # pause temporarily
```

3. The L2 `openai_compat` provider (v0.3): config-only.

## 6. Reverse constraints (keeping "flexible" from turning into "out of control")

- Every registered item must be enumerable at `/api/v1/extensions` (the three kinds — channel/processor/analyzer — plus version and origin, built-in/third-party), visible on the UI extensions page — auditable flexibility.
- Third-party extensions do not enter this repository's mainline (the ecosystem maintains them in their own repos); this repository guarantees only interface stability: the three interfaces `Channel`/`Processor`/`Analyzer` are treated from v0.1 on as **externally stable contracts** (the go.mod module path is settled; can third parties `import .../internal/...`? — **no**, internal rejects external imports; hence the interface package lives at `pkg/bellapi/`, finalized in v0.1).

## 7. New protocol checklist (v0.3, #124)

1. Add `internal/ingest/<proto>` decoder returning `*bellapi.Event` with its protocol-native error envelope.
2. Add the protocol constant to `internal/ingest/protocol` (accepted set; token `protocols` stays explicit, empty = fail-closed).
3. Map success/error envelopes in `internal/ingest/hook` and add a `detect` branch; any irreducible ambiguity must use `verdict.fallback` + `compat.ambiguous` tag (never silent default).
4. Reuse `entry.Accepts` gate, rejection metrics and `bell_ingest_protocol_total{protocol}`.
5. Add decoder + hook detection/disabled/ambiguity + API token tests, and update `docs/ingest-guide.md`, `docs/api.md`, `docs/reference.md` and CHANGELOG. Never reintroduce the removed private webhook endpoint (#110).

## 8. New channel checklist (v0.3, #124)

1. Add `internal/channel/<name>.go` implementing `bellapi.Channel` and `Register`; declare mustCfg/recipientKeys; keep `Send` dumb (retry/rate-limit/audit live in dispatch).
2. Respect `broadcast|template` modes: broadcast requires recipients; template is subscription-only and rejected by rules/escalation/digest/health-check.
3. Add `channelSchema.js` fields (form editor/validation/JSON mode reuse it) + i18n labels.
4. Add Apprise/Shoutrrr/bell:// mapping in `internal/channelurl` and mark credential fields for masked export.
5. Add conformance + schema alignment + test/notify API tests; update channels/API/reference/user-guide docs (zh/en) and CHANGELOG.
