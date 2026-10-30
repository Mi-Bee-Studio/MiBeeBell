package pipeline

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// aiCallTimeout is the DEFAULT per-call ceiling (research §6.1 iron rule 2:
// inference over 2s degrades to the L0 template). Analyzers may declare a
// larger ceiling via the optional TimeoutAware interface — cloud L2
// providers (OpenRouter-class latency ≫ 2s) legitimately need it.
const aiCallTimeout = 2 * time.Second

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

// PipelineBudget returns the per-event context ceiling the sink should use:
// the base pipeline cost plus every analyzer's declared ceiling (they run
// sequentially inside the one enrich gate). Without this the outer context
// silently clamps slow-but-declared cloud analyzers.
func PipelineBudget(base time.Duration, analyzers []bellapi.Analyzer) time.Duration {
	for _, a := range analyzers {
		base += AnalyzerTimeout(a)
	}
	return base
}

// AIConfig assembles the Analyzer mount point. The research §6.5
// mechanisms live here, transparent to the analyzers: daily budget
// breaker (tier-2 cloud calls only — tier-1 local models are free and
// µs-class, so they never burn budget), cluster-key cache; funnel
// pre-filtering is done by the gates upstream (only gate survivors reach
// this stage at all).
type AIConfig struct {
	Analyzers         []bellapi.Analyzer // called in order, first success wins
	DailyBudget       int                // TIER-2 analyzer calls per UTC day; <=0 disables tier-2 only
	CacheTTL          time.Duration      // cluster-key cache; default 10m, <0 disables
	Clock             func() time.Time   // test seam
	OnBudgetExhausted func(time.Time)    // fired once per day when the breaker trips
	Logger            *slog.Logger
}

type cacheEntry struct {
	enr      bellapi.Enrichment
	analyzer string
	at       time.Time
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
}

func newEnrichGate(cfg AIConfig) *enrichGate {
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = 10 * time.Minute
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &enrichGate{cfg: cfg, logger: cfg.Logger, cache: map[string]cacheEntry{}}
}

func (e *enrichGate) Name() string         { return "enrich" }
func (e *enrichGate) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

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
			return bellapi.Decision{Modified: applyEnrichment(ev, ent.enr)}, nil
		}
	}
	e.mu.Unlock()

	// Layered semantics (ADR-031): analyzers run IN ORDER and their
	// enrichments MERGE — tier-1 triage (severity hint, fast tags) and
	// tier-2 summary complement each other; first-non-empty wins per field
	// so tier-1 keeps priority on severity, tier-2 supplies the summary.
	// A failing or budget-skipped analyzer degrades to "contributes
	// nothing"; the event always passes (iron rule 1).
	combined := bellapi.Enrichment{}
	var ran []string
	for _, a := range e.cfg.Analyzers {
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
		enr, err := a.Analyze(actx, ev)
		cancel()
		if err != nil {
			e.logger.Warn("analyzer failed, degrading (its enrichment skipped)", "analyzer", a.Name(), "err", err)
			metrics.AICalls.WithLabelValues(a.Name(), "error").Inc()
			continue
		}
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
	return bellapi.Decision{}, nil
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
