package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAnalyzer struct {
	name  string
	tier  int
	err   error
	enr   bellapi.Enrichment
	calls int
	mu    sync.Mutex
}

func (f *fakeAnalyzer) Name() string { return f.name }
func (f *fakeAnalyzer) Tier() int    { return f.tier }
func (f *fakeAnalyzer) Analyze(_ context.Context, _ *bellapi.Event) (bellapi.Enrichment, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return bellapi.Enrichment{}, f.err
	}
	return f.enr, nil
}

// fakeClock returns a controllable clock and the pointer to its time.
func fakeClock(t time.Time) (func() time.Time, *time.Time) {
	p := &t
	return func() time.Time { return *p }, p
}

func baseEvent() *bellapi.Event {
	return &bellapi.Event{Source: "mibee-nvr", SourceRef: "cam-1", Type: "device_lost",
		Severity: "critical", Title: "t", Body: "原始正文",
		Tags: map[string]string{"camera_name": "权威值"}, DedupKey: "dk-1"}
}

func withKey(key string) *bellapi.Event {
	e := baseEvent()
	e.DedupKey = key
	return e
}

func TestEnrichGateAppliesEnrichment(t *testing.T) {
	a := &fakeAnalyzer{name: "fa", enr: bellapi.Enrichment{
		Summary: "AI 摘要：夜间高频失联", SeverityHint: "warning",
		Tags:        map[string]string{"pattern": "夜间高频", "camera_name": "覆盖尝试"},
		ClusterHint: "power-zone-a",
	}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10, CacheTTL: time.Minute})

	ev := baseEvent()
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Modified)

	assert.True(t, strings.HasPrefix(ev.Body, "AI 摘要"), "summary prepended: %q", ev.Body)
	assert.Contains(t, ev.Body, "原始正文")
	assert.Equal(t, "warning", ev.Severity, "downgrade hint applied")
	assert.Equal(t, "critical", ev.Tags["ai_severity_from"], "original severity kept for audit")
	assert.Equal(t, "夜间高频", ev.Tags["pattern"])
	assert.Equal(t, "权威值", ev.Tags["camera_name"], "append-only, never overwrite")
	assert.Equal(t, "power-zone-a", ev.Tags["ai_cluster_hint"])
}

func TestEnrichGateNeverEscalates(t *testing.T) {
	a := &fakeAnalyzer{name: "fa", enr: bellapi.Enrichment{SeverityHint: "critical", Summary: "s"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10})
	ev := baseEvent()
	ev.Severity = "error"

	_, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.Equal(t, "error", ev.Severity, "escalation hint ignored (ADR-009)")
	assert.NotContains(t, ev.Tags, "ai_severity_from")
}

func TestEnrichGateBudgetBreaker(t *testing.T) {
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	clock, p := fakeClock(base)
	var trips int
	var tripMu sync.Mutex
	a := &fakeAnalyzer{name: "fa", tier: 2, enr: bellapi.Enrichment{Summary: "s"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 1,
		Clock: clock, OnBudgetExhausted: func(time.Time) {
			tripMu.Lock()
			trips++
			tripMu.Unlock()
		}})

	// call 1: within budget
	_, err := g.Process(context.Background(), withKey("dk-1"), nil)
	require.NoError(t, err)
	assert.Equal(t, 1, a.calls)

	// call 2: breaker open — analyzer skipped, one trip event, event untouched
	ev2 := withKey("dk-2")
	_, err = g.Process(context.Background(), ev2, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, a.calls, "budget exhausted: analyzer skipped")
	assert.Equal(t, "原始正文", ev2.Body)
	assert.Equal(t, 1, trips, "breaker fired exactly once")

	// call 3: still open, still one trip
	_, _ = g.Process(context.Background(), withKey("dk-2b"), nil)
	assert.Equal(t, 1, trips)

	// next day: counter resets
	*p = base.Add(26 * time.Hour)
	_, err = g.Process(context.Background(), withKey("dk-3"), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, a.calls, "new day, budget restored")
	assert.Equal(t, 1, trips, "no re-trip")
}

func TestEnrichGateCache(t *testing.T) {
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	clock, p := fakeClock(base)
	a := &fakeAnalyzer{name: "fa", enr: bellapi.Enrichment{Summary: "s"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 100,
		CacheTTL: time.Minute, Clock: clock})

	_, _ = g.Process(context.Background(), baseEvent(), nil)
	_, _ = g.Process(context.Background(), baseEvent(), nil)
	assert.Equal(t, 1, a.calls, "same dedup cluster → cache hit, one call")

	_, _ = g.Process(context.Background(), withKey("dk-other"), nil)
	assert.Equal(t, 2, a.calls, "different cluster → fresh call")

	*p = base.Add(2 * time.Minute)
	_, _ = g.Process(context.Background(), baseEvent(), nil)
	assert.Equal(t, 3, a.calls, "cache expired by TTL")
}

func TestEnrichGateDegradesOnAnalyzerError(t *testing.T) {
	a := &fakeAnalyzer{name: "fa", err: errors.New("boom")}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10})
	ev := baseEvent()
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err, "gate itself never errors the event through")
	assert.False(t, d.Modified)
	assert.Equal(t, "原始正文", ev.Body)
}

func TestEnrichGateFailover(t *testing.T) {
	bad := &fakeAnalyzer{name: "bad", err: errors.New("down")}
	good := &fakeAnalyzer{name: "good", enr: bellapi.Enrichment{Summary: "来自备胎"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{bad, good}, DailyBudget: 10})
	ev := baseEvent()
	_, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, bad.calls)
	assert.Equal(t, 1, good.calls)
	assert.Contains(t, ev.Body, "来自备胎")
}

func TestEnrichGateNoAnalyzersPassthrough(t *testing.T) {
	g := newEnrichGate(AIConfig{})
	ev := baseEvent()
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.False(t, d.Modified)
}

// tier-1 local models (embedded student / LAN laya) are free and µs-class:
// they must keep answering after the tier-2 budget trips, and must not
// consume budget themselves.
func TestEnrichGateTier1ExemptFromBudget(t *testing.T) {
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	clock, _ := fakeClock(base)
	local := &fakeAnalyzer{name: "local", tier: 1, enr: bellapi.Enrichment{Tags: map[string]string{"ai_decision": "needs_attention"}}}
	cloud := &fakeAnalyzer{name: "cloud", tier: 2, enr: bellapi.Enrichment{Summary: "云摘要"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud}, DailyBudget: 1, CacheTTL: -1, Clock: clock})

	// call 1: local tier-1 wins first (does not burn the single budget slot)
	ev1 := withKey("dk-a")
	_, err := g.Process(context.Background(), ev1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, local.calls)
	assert.Equal(t, 0, cloud.calls, "first-success-wins: cloud never reached")
	assert.Contains(t, ev1.Tags, "ai_decision")

	// local-only second call at budget 0 still answers (budget 0 = tier-2 off)
	g0 := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local}, DailyBudget: 0, CacheTTL: -1, Clock: clock})
	ev2 := withKey("dk-b")
	_, err = g0.Process(context.Background(), ev2, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, local.calls)
	assert.Contains(t, ev2.Tags, "ai_decision", "budget 0 must not disable the free tier")
}
