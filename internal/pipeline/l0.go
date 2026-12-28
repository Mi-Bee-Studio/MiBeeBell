package pipeline

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── ewma_tagger (PreRoute): burst-frequency tagging ────────────────────

// ewmaTagger tracks inter-arrival time per (source|type) with an EWMA and
// tags bursts (`frequency_anomaly=true`) so downstream rules/consumers can
// react to event storms (L0, research §6.3; reuses the NVR ema_alpha idea).
type ewmaTagger struct {
	alpha float64
	clock func() time.Time

	mu       sync.Mutex
	last     map[string]time.Time
	interval map[string]float64 // ewma of seconds between events
}

func newEWMATagger(alpha float64, clock func() time.Time) *ewmaTagger {
	if alpha <= 0 || alpha > 1 {
		alpha = 0.3
	}
	if clock == nil {
		clock = time.Now
	}
	return &ewmaTagger{alpha: alpha, clock: clock, last: map[string]time.Time{}, interval: map[string]float64{}}
}

func (p *ewmaTagger) Name() string         { return "ewma_tagger" }
func (p *ewmaTagger) Stage() bellapi.Stage { return bellapi.StagePreRoute }

func (p *ewmaTagger) Process(_ context.Context, ev *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	key := ev.Source + "|" + ev.Type
	now := p.clock()

	p.mu.Lock()
	last, seen := p.last[key]
	p.last[key] = now
	if !seen {
		p.mu.Unlock()
		return bellapi.Decision{}, nil
	}
	interval := now.Sub(last).Seconds()
	ewma, has := p.interval[key]
	if !has {
		ewma = interval
	}
	ewma = p.alpha*interval + (1-p.alpha)*ewma
	p.interval[key] = ewma
	p.mu.Unlock()

	// burst: this arrival came far faster than the learned baseline
	if has && ewma > 1 && interval < ewma/3 {
		if ev.Tags == nil {
			ev.Tags = map[string]string{}
		}
		ev.Tags["frequency_anomaly"] = "true"
		return bellapi.Decision{Modified: true, Reason: "burst"}, nil
	}
	return bellapi.Decision{}, nil
}

// ── simagg (PreDispatch): signature-similarity aggregation ─────────────

// simAggGate merges same-source_ref events whose signatures (type + title
// tokens) are near-identical within the window — the v0.1 stand-in for the
// DTW aggregation slot (docs/pipeline.md §3): 30 motion events in 30s with
// slightly different titles collapse into one notification.
type simAggGate struct {
	window    time.Duration
	threshold float64
}

func newSimAgg(window time.Duration, threshold float64) *simAggGate {
	if window <= 0 {
		window = time.Minute
	}
	if threshold <= 0 || threshold > 1 {
		threshold = 0.85
	}
	return &simAggGate{window: window, threshold: threshold}
}

func (g *simAggGate) Name() string         { return "simagg" }
func (g *simAggGate) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

func (g *simAggGate) Process(_ context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() || ev.SourceRef == "" {
		return bellapi.Decision{}, nil
	}
	fs, ok := st.(*State)
	if !ok {
		return bellapi.Decision{}, nil
	}
	sig := signature(ev)
	for _, prev := range fs.RecentBySourceRef(ev.SourceRef, g.window, ev.ID) {
		if jaccard(sig, signature(prev)) >= g.threshold {
			return bellapi.Decision{Drop: true, Reason: "simagg: similar to recent " + prev.ID}, nil
		}
	}
	return bellapi.Decision{}, nil
}

func signature(ev *bellapi.Event) map[string]struct{} {
	tokens := map[string]struct{}{}
	tokens[ev.Type] = struct{}{}
	for _, tk := range strings.FieldsFunc(ev.Title, func(r rune) bool {
		return r == ' ' || r == '/' || r == ':' || r == ',' || r == '-'
	}) {
		if tk != "" {
			tokens[tk] = struct{}{}
		}
	}
	if z := ev.Tags["zone"]; z != "" {
		tokens["zone:"+z] = struct{}{}
	}
	return tokens
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// ── common_cause (PreDispatch): one root cause, many alerts ────────────

// commonCauseGate drops follow-up alerts once enough distinct devices of the
// same zone (or upstream) fired within the window: the first few pass, the
// storm collapses (e.g. switch outage → 30 device_lost alerts).
type commonCauseGate struct {
	window    time.Duration
	threshold int
}

func newCommonCause(window time.Duration, threshold int) *commonCauseGate {
	if window <= 0 {
		window = time.Minute
	}
	if threshold <= 0 {
		threshold = 3
	}
	return &commonCauseGate{window: window, threshold: threshold}
}

func (g *commonCauseGate) Name() string         { return "common_cause" }
func (g *commonCauseGate) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

func (g *commonCauseGate) Process(_ context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() {
		return bellapi.Decision{}, nil
	}
	zone := ev.Tags["zone"]
	if zone == "" {
		zone = ev.Tags["upstream"]
	}
	if zone == "" {
		return bellapi.Decision{}, nil
	}
	fs, ok := st.(*State)
	if !ok {
		return bellapi.Decision{}, nil
	}
	// count distinct devices including the current one: with threshold=3,
	// two alerts pass and the third collapses
	refs := map[string]bool{}
	if ev.SourceRef != "" {
		refs[ev.SourceRef] = true
	}
	for _, prev := range fs.eventsSince(g.window) {
		if prev.ID == ev.ID {
			continue
		}
		z := prev.Tags["zone"]
		if z == "" {
			z = prev.Tags["upstream"]
		}
		if z == zone && prev.SourceRef != "" {
			refs[prev.SourceRef] = true
		}
	}
	if len(refs) >= g.threshold {
		return bellapi.Decision{Drop: true, Reason: fmt.Sprintf("common_cause: zone=%s ×%d devices", zone, len(refs))}, nil
	}
	return bellapi.Decision{}, nil
}

// ── dependency_suppress (PreDispatch) ──────────────────────────────────

// dependencySuppressGate suppresses derived alerts when the thing they
// depend on (tags.depends_on, e.g. the NVR itself) is down: "NVR offline"
// must not fan out into "camera stream lost" ×N.
type dependencySuppressGate struct {
	window time.Duration
}

func newDependencySuppress(window time.Duration) *dependencySuppressGate {
	if window <= 0 {
		window = 5 * time.Minute
	}
	return &dependencySuppressGate{window: window}
}

func (g *dependencySuppressGate) Name() string         { return "dependency_suppress" }
func (g *dependencySuppressGate) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

func (g *dependencySuppressGate) Process(_ context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() {
		return bellapi.Decision{}, nil
	}
	dep := ev.Tags["depends_on"]
	if dep == "" {
		return bellapi.Decision{}, nil
	}
	fs, ok := st.(*State)
	if !ok {
		return bellapi.Decision{}, nil
	}
	for _, prev := range fs.RecentBySourceRef(dep, g.window, ev.ID) {
		if bellapi.SeverityRank(prev.Severity) >= bellapi.SeverityRank(bellapi.SeverityError) {
			return bellapi.Decision{Drop: true, Reason: "dependency_suppress: " + dep + " down"}, nil
		}
	}
	return bellapi.Decision{}, nil
}

// ── enrich (PreDispatch): AI analyzer placeholder ──────────────────────

// eventsSince returns recent events within the window, newest first
// (internal helper for zone fan-out counting).
func (s *State) eventsSince(window time.Duration) []*bellapi.Event {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*bellapi.Event
	for i := len(s.events) - 1; i >= 0; i-- {
		if now.Sub(arrival(s.events[i])) > window {
			continue
		}
		out = append(out, s.events[i])
	}
	// deterministic order for tests
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
