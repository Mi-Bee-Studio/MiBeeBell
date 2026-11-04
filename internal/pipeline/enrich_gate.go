package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// aiCallTimeout is the DEFAULT per-call ceiling (research §6.1 iron rule 2:
// inference over 2s degrades to the L0 template). Analyzers may declare a
// larger ceiling via the optional TimeoutAware interface — cloud L2
// providers (OpenRouter-class latency ≫ 2s) legitimately need it.
const aiCallTimeout = 2 * time.Second

// Degradation defaults (ADR-032): a failing analyzer never blocks the event,
// but persistent failures trip a per-analyzer breaker so a dead L2 endpoint
// does not burn the per-event budget timeout after timeout.
const (
	DefaultBreakerThreshold = 3
	DefaultBreakerCooldown  = time.Minute
)

// Breaker states (classic three-state machine).
const (
	breakerClosed   = "closed"
	breakerOpen     = "open"
	breakerHalfOpen = "half_open"
)

// TimeoutAware lets an analyzer raise its own call ceiling above the 2s
// iron-rule default (its own client timeout stays the real bound).
type TimeoutAware interface{ Timeout() time.Duration }

// AnalyzerTimeout returns one analyzer's call ceiling: its declared
// Timeout() when positive, else the 2s iron-rule default.
func AnalyzerTimeout(a bellapi.Analyzer) time.Duration {
	if ta, ok := a.(TimeoutAware); ok {
		if d := ta.Timeout(); d > 0 {
			return d
		}
	}
	return aiCallTimeout
}

// Budget returns the per-event context ceiling the sink should use:
// the base pipeline cost plus every analyzer's declared ceiling (they run
// sequentially inside the one enrich gate). Without this the outer context
// silently clamps slow-but-declared cloud analyzers.
func Budget(base time.Duration, analyzers []bellapi.Analyzer) time.Duration {
	for _, a := range analyzers {
		base += AnalyzerTimeout(a)
	}
	return base
}

// AIConfig assembles the Analyzer mount point. The research §6.5
// mechanisms live here, transparent to the analyzers: daily budget
// breaker (tier-2 cloud calls only — tier-1 local models are free and
// µs-class, so they never burn budget), cluster-key cache, per-analyzer
// failure breaker (ADR-032); funnel pre-filtering is done by the gates
// upstream (only gate survivors reach this stage at all).
type AIConfig struct {
	Analyzers         []bellapi.Analyzer // called in order; enrichments merge (ADR-031)
	DailyBudget       int                // TIER-2 analyzer calls per UTC day; <=0 disables tier-2 only
	CacheTTL          time.Duration      // cluster-key cache; default 10m, <0 disables
	Clock             func() time.Time   // test seam
	OnBudgetExhausted func(time.Time)    // fired once per day when the budget breaker trips
	// BreakerThreshold is the number of consecutive analyzer failures
	// (error/timeout/panic) that trips that analyzer's breaker; <0 disables
	// the breaker, 0 = DefaultBreakerThreshold.
	BreakerThreshold int
	// BreakerCooldown is how long an open breaker fast-fails before the
	// half-open probe; 0 = DefaultBreakerCooldown.
	BreakerCooldown time.Duration
	// OnAnalyzerDegraded fires on every closed→open transition (the
	// self-alert hook — main publishes an ai.analyzer_degraded event so
	// "AI 层挂了" is discoverable like any other alert).
	OnAnalyzerDegraded func(name, reason string)
	Logger             *slog.Logger
}

// AnalyzerStatus is one analyzer' health snapshot (GET /api/v1/ai/status).
type AnalyzerStatus struct {
	Name             string     `json:"name"`
	Tier             int        `json:"tier"`
	State            string     `json:"state"` // ok | degraded | half_open | breaker_open
	ConsecutiveFails int        `json:"consecutive_errors"`
	LastReason       string     `json:"last_reason,omitempty"` // timeout | panic | error
	LastError        string     `json:"last_error,omitempty"`
	LastErrorAt      *time.Time `json:"last_error_at,omitempty"`
	LastOKAt         *time.Time `json:"last_ok_at,omitempty"`
	BreakerOpens     int64      `json:"breaker_opens"`
}

// GateStatus is one ADR-036 pipeline gate's live counters + arm state.
type GateStatus struct {
	Enabled   bool  `json:"enabled"`
	Shadow    bool  `json:"shadow"`
	Suppress  int64 `json:"suppress"`
	Aggregate int64 `json:"aggregate"`
	FastLane  int64 `json:"fast_lane"`
	Passed    int64 `json:"passed"`
	Shadowed  int64 `json:"shadowed"`
	Errors    int64 `json:"errors"`
}

// AIStatusSnapshot is the live AI-layer health (the "可发现" surface).
type AIStatusSnapshot struct {
	Degraded    bool             `json:"degraded"`     // any analyzer failing (incl. breaker open)
	BreakerOpen bool             `json:"breaker_open"` // any breaker currently open/half-open
	DailyBudget int              `json:"daily_budget"` // tier-2 budget for today (0 = tier-2 off)
	Tier2Used   int              `json:"tier2_used_today"`
	Analyzers   []AnalyzerStatus `json:"analyzers"`
	// ADR-036 pipeline gates (all off = empty/omitted)
	Gates map[string]GateStatus `json:"gates,omitempty"`
}

type cacheEntry struct {
	enr      bellapi.Enrichment
	analyzer string
	at       time.Time
}

// breakerEntry is one analyzer's failure state machine.
type breakerEntry struct {
	name        string
	tier        int
	fails       int
	state       string
	openedAt    time.Time
	opens       int64
	lastReason  string
	lastError   string
	lastErrorAt time.Time
	lastOKAt    time.Time
}

// enrichGate is the Analyzer mount point (ADR-028 axis three, ADR-009: AI
// may only annotate, never gate — Process never drops or fast-releases).
type enrichGate struct {
	cfg    AIConfig
	logger *slog.Logger

	mu      sync.Mutex
	day     string
	used    int
	tripped bool
	cache   map[string]cacheEntry
	breaker map[string]*breakerEntry
}

func newEnrichGate(cfg AIConfig) *enrichGate {
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = 10 * time.Minute
	}
	if cfg.BreakerThreshold == 0 {
		cfg.BreakerThreshold = DefaultBreakerThreshold
	}
	if cfg.BreakerCooldown <= 0 {
		cfg.BreakerCooldown = DefaultBreakerCooldown
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &enrichGate{cfg: cfg, logger: cfg.Logger,
		cache: map[string]cacheEntry{}, breaker: map[string]*breakerEntry{}}
}

func (e *enrichGate) Name() string         { return "enrich" }
func (e *enrichGate) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

// degradedMark is the single "name:reason" annotation unit.
type degradedMark struct{ name, reason string }

func (e *enrichGate) Process(ctx context.Context, ev *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	if len(e.cfg.Analyzers) == 0 {
		return bellapi.Decision{}, nil
	}
	now := e.cfg.Clock()
	day := now.UTC().Format("2006-01-02")

	e.mu.Lock()
	if day != e.day {
		e.day, e.used, e.tripped = day, 0, false
	}
	key := cacheKey(ev)
	if e.cfg.CacheTTL > 0 {
		if ent, ok := e.cache[key]; ok && now.Sub(ent.at) < e.cfg.CacheTTL {
			e.mu.Unlock()
			metrics.AICalls.WithLabelValues(ent.analyzer, "cache_hit").Inc()
			modified := applyEnrichment(ev, ent.enr)
			// A cached success still owes the reader an honest degraded
			// annotation when an analyzer is currently broken (ADR-032).
			if marks := e.liveDegraded(); len(marks) > 0 {
				annotateDegraded(ev, marks)
				modified = true
			}
			return bellapi.Decision{Modified: modified}, nil
		}
	}
	e.mu.Unlock()

	// Layered semantics (ADR-031): analyzers run IN ORDER and their
	// enrichments MERGE — tier-1 triage (severity hint, fast tags) and
	// tier-2 summary complement each other; first-non-empty wins per field
	// so tier-1 keeps priority on severity, tier-2 supplies the summary.
	// A failing, timed-out, panicking or breaker-open analyzer degrades to
	// "contributes nothing" AND is annotated (ai_degraded tag + body
	// marker); the event always passes (iron rule 1, ADR-032).
	combined := bellapi.Enrichment{}
	var ran []string
	var marks []degradedMark
	for _, a := range e.cfg.Analyzers {
		// per-analyzer breaker: open = fast-fail without touching the
		// endpoint (a dead L2 must not eat its timeout per event)
		if skip := e.beforeCall(a, now); skip {
			marks = append(marks, degradedMark{a.Name(), "breaker_open"})
			metrics.AICalls.WithLabelValues(a.Name(), "breaker_skipped").Inc()
			continue
		}
		// the daily budget breaker gates tier-2 (cloud, metered) calls only;
		// tier-1 local models (remote laya, embedded student) are free
		if a.Tier() == 2 {
			e.mu.Lock()
			exhausted := e.used >= e.cfg.DailyBudget
			if exhausted && !e.tripped {
				e.tripped = true
				e.mu.Unlock()
				e.logger.Warn("AI daily budget exhausted — tier-2 analyzers off for the rest of the day",
					"budget", e.cfg.DailyBudget)
				if e.cfg.OnBudgetExhausted != nil {
					e.cfg.OnBudgetExhausted(now)
				}
				metrics.AICalls.WithLabelValues("", "budget_skipped").Inc()
				continue
			}
			if exhausted {
				e.mu.Unlock()
				metrics.AICalls.WithLabelValues("", "budget_skipped").Inc()
				continue
			}
			e.mu.Unlock()
		}
		actx, cancel := context.WithTimeout(ctx, AnalyzerTimeout(a))
		enr, reason, err := e.safeAnalyze(actx, a, ev)
		cancel()
		if err != nil {
			opened := e.recordFailure(a, reason, err, now)
			e.logger.Warn("analyzer failed, degrading (its enrichment skipped)",
				"analyzer", a.Name(), "reason", reason, "err", err)
			metrics.AICalls.WithLabelValues(a.Name(), reason).Inc()
			marks = append(marks, degradedMark{a.Name(), reason})
			if opened && e.cfg.OnAnalyzerDegraded != nil {
				e.cfg.OnAnalyzerDegraded(a.Name(), reason)
			}
			continue
		}
		e.recordSuccess(a, now)
		e.mu.Lock()
		if a.Tier() == 2 {
			e.used++
		}
		e.mu.Unlock()
		metrics.AICalls.WithLabelValues(a.Name(), "ok").Inc()
		ran = append(ran, a.Name())
		if combined.Summary == "" {
			combined.Summary = enr.Summary
		}
		if combined.SeverityHint == "" {
			combined.SeverityHint = enr.SeverityHint
		}
		if combined.ClusterHint == "" {
			combined.ClusterHint = enr.ClusterHint
		}
		for k, v := range enr.Tags {
			if combined.Tags == nil {
				combined.Tags = map[string]string{}
			}
			if _, exists := combined.Tags[k]; !exists {
				combined.Tags[k] = v
			}
		}
	}
	if len(marks) > 0 {
		annotateDegraded(ev, marks)
	}
	if len(ran) > 0 {
		e.mu.Lock()
		if e.cfg.CacheTTL > 0 {
			e.cache[key] = cacheEntry{enr: combined, analyzer: strings.Join(ran, "+"), at: now}
		}
		e.mu.Unlock()
		if applyEnrichment(ev, combined) {
			return bellapi.Decision{Modified: true}, nil
		}
	}
	if len(marks) > 0 {
		return bellapi.Decision{Modified: true}, nil // annotation alone counts as a change
	}
	return bellapi.Decision{}, nil
}

// safeAnalyze isolates one analyzer call: a panic becomes a classified
// failure instead of escaping into the runner's whole-pipeline recovery
// (ADR-032 — one broken analyzer must not cost the others their turn).
// It also owns the analyzer's OTel span.
func (e *enrichGate) safeAnalyze(ctx context.Context, a bellapi.Analyzer, ev *bellapi.Event) (enr bellapi.Enrichment, reason string, err error) {
	ctx, span := otel.Tracer("mibee-bell/ai").Start(ctx, "bell.ai.analyzer",
		trace.WithAttributes(
			attribute.String("bell.analyzer", a.Name()),
			attribute.Int("bell.tier", a.Tier()),
		))
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic: %v", rec)
			reason = "panic"
			span.SetStatus(codes.Error, "analyzer panic")
			span.RecordError(err)
		}
		if err != nil {
			if reason == "" {
				reason = failureReason(err)
			}
			span.SetAttributes(attribute.String("bell.ai.result", reason))
			span.SetStatus(codes.Error, reason)
		} else {
			span.SetAttributes(attribute.String("bell.ai.result", "ok"))
		}
		span.End()
	}()
	enr, err = a.Analyze(ctx, ev)
	return enr, "", err
}

// failureReason classifies an analyzer failure for metrics/annotation.
func failureReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if strings.HasPrefix(err.Error(), "panic:") {
		return "panic"
	}
	return "error"
}

// beforeCall runs the breaker state machine's pre-call step; true means
// "do not call the analyzer this time".
func (e *enrichGate) beforeCall(a bellapi.Analyzer, now time.Time) bool {
	if e.cfg.BreakerThreshold < 0 {
		return false // breaker disabled
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	be := e.ensureEntry(a)
	if be.state == breakerOpen {
		if now.Sub(be.openedAt) >= e.cfg.BreakerCooldown {
			be.state = breakerHalfOpen // probe allowed
			e.setBreakerGauge(be)
			return false
		}
		return true
	}
	return false
}

// recordFailure updates the breaker after a failed call; returns true when
// this failure OPENED the breaker (closed→open or half-open probe failed).
func (e *enrichGate) recordFailure(a bellapi.Analyzer, reason string, err error, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	be := e.ensureEntry(a)
	be.fails++
	be.lastReason, be.lastError, be.lastErrorAt = reason, err.Error(), now
	if be.state == breakerHalfOpen || (be.state == breakerClosed && be.fails >= e.cfg.BreakerThreshold) {
		be.state = breakerOpen
		be.openedAt = now
		be.opens++
		e.setBreakerGauge(be)
		metrics.AIBreakerOpens.WithLabelValues(a.Name()).Inc()
		return true
	}
	return false
}

// recordSuccess closes the breaker and forgets the failure streak.
func (e *enrichGate) recordSuccess(a bellapi.Analyzer, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	be := e.ensureEntry(a)
	be.fails = 0
	be.lastOKAt = now
	if be.state != breakerClosed {
		be.state = breakerClosed
		e.setBreakerGauge(be)
	}
}

func (e *enrichGate) ensureEntry(a bellapi.Analyzer) *breakerEntry {
	be, ok := e.breaker[a.Name()]
	if !ok {
		be = &breakerEntry{name: a.Name(), tier: a.Tier(), state: breakerClosed}
		e.breaker[a.Name()] = be
		e.setBreakerGauge(be)
	}
	return be
}

// setBreakerGauge keeps bell_ai_breaker_state{analyzer,state} at 1 for the
// current state and 0 for the others (caller holds e.mu).
func (e *enrichGate) setBreakerGauge(be *breakerEntry) {
	metrics.AIBreakerState.WithLabelValues(be.name, breakerClosed).Set(0)
	metrics.AIBreakerState.WithLabelValues(be.name, breakerOpen).Set(0)
	metrics.AIBreakerState.WithLabelValues(be.name, breakerHalfOpen).Set(0)
	metrics.AIBreakerState.WithLabelValues(be.name, be.state).Set(1)
}

// liveDegraded lists analyzers whose breaker is currently open or probing —
// a cached enrichment must still carry their degradation annotation.
func (e *enrichGate) liveDegraded() []degradedMark {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []degradedMark
	for name, be := range e.breaker {
		if be.state != breakerClosed {
			out = append(out, degradedMark{name, "breaker_open"})
		}
	}
	return out
}

// annotateDegraded stamps the degradation contract onto the event (ADR-032):
// a machine-readable tag (flows into the notification record, never the
// events table — the event row is persisted before the pipeline runs) and a
// human-visible body marker so every delivered channel carries it.
func annotateDegraded(ev *bellapi.Event, marks []degradedMark) {
	parts := make([]string, len(marks))
	for i, m := range marks {
		parts[i] = m.name + ":" + m.reason
	}
	joined := strings.Join(parts, ", ")
	if ev.Tags == nil {
		ev.Tags = map[string]string{}
	}
	// keep the first annotation authoritative on multi-stage repeats
	if _, exists := ev.Tags["ai_degraded"]; !exists {
		ev.Tags["ai_degraded"] = joined
	}
	if !strings.Contains(ev.Body, "[AI增强降级] ") {
		ev.Body += "\n\n[AI增强降级] " + joined
	}
}

// Status returns a consistent AI-layer health snapshot (thread-safe copy).
func (e *enrichGate) Status() AIStatusSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	snap := AIStatusSnapshot{DailyBudget: e.cfg.DailyBudget, Tier2Used: e.used}
	// mounted analyzers first (zero-stats rows until first call — the health
	// card must be visible from boot, not appear only after the first event)
	rows := make(map[string]AnalyzerStatus, len(e.cfg.Analyzers))
	for _, a := range e.cfg.Analyzers {
		rows[a.Name()] = AnalyzerStatus{Name: a.Name(), Tier: a.Tier(), State: "ok"}
	}
	for name, be := range e.breaker {
		st := AnalyzerStatus{
			Name: name, Tier: be.tier, ConsecutiveFails: be.fails,
			LastReason: be.lastReason, LastError: be.lastError, BreakerOpens: be.opens,
		}
		switch {
		case be.state == breakerOpen:
			st.State = "breaker_open"
			snap.BreakerOpen = true
		case be.state == breakerHalfOpen:
			st.State = "half_open"
			snap.BreakerOpen = true
		case be.fails > 0:
			st.State = "degraded"
		default:
			st.State = "ok"
		}
		if st.State != "ok" {
			snap.Degraded = true
		}
		if !be.lastErrorAt.IsZero() {
			t := be.lastErrorAt
			st.LastErrorAt = &t
		}
		if !be.lastOKAt.IsZero() {
			t := be.lastOKAt
			st.LastOKAt = &t
		}
		rows[name] = st // live stats win over the zero-stats mount row
	}
	for _, st := range rows {
		snap.Analyzers = append(snap.Analyzers, st)
	}
	// deterministic order (map iteration varies)
	for i := 1; i < len(snap.Analyzers); i++ {
		for j := i; j > 0 && snap.Analyzers[j-1].Name > snap.Analyzers[j].Name; j-- {
			snap.Analyzers[j-1], snap.Analyzers[j] = snap.Analyzers[j], snap.Analyzers[j-1]
		}
	}
	return snap
}

// cacheKey groups a dedup cluster into one analysis unit (research §6.5
// mechanism 2: the AI request unit is the cluster, not the event — the
// dedup gate has already merged the cluster upstream).
func cacheKey(ev *bellapi.Event) string {
	if ev.DedupKey != "" {
		return ev.DedupKey
	}
	return ev.Type + "|" + ev.SourceRef
}

// applyEnrichment annotates the event; returns whether anything changed.
func applyEnrichment(ev *bellapi.Event, enr bellapi.Enrichment) bool {
	modified := false
	if enr.Summary != "" {
		ev.Body = enr.Summary + "\n\n" + ev.Body
		modified = true
	}
	if ev.Tags == nil && (len(enr.Tags) > 0 || enr.ClusterHint != "") {
		ev.Tags = map[string]string{}
	}
	for k, v := range enr.Tags {
		if _, exists := ev.Tags[k]; exists {
			continue // append-only, authoritative tags win
		}
		ev.Tags[k] = v
		modified = true
	}
	if enr.ClusterHint != "" {
		if _, exists := ev.Tags["ai_cluster_hint"]; !exists {
			ev.Tags["ai_cluster_hint"] = enr.ClusterHint
			modified = true
		}
	}
	// ADR-009: severity hints may only downgrade, never escalate
	if enr.SeverityHint != "" &&
		bellapi.SeverityRank(enr.SeverityHint) > 0 &&
		bellapi.SeverityRank(enr.SeverityHint) < bellapi.SeverityRank(ev.Severity) {
		ev.Tags["ai_severity_from"] = ev.Severity
		ev.Severity = enr.SeverityHint
		modified = true
	}
	return modified
}
