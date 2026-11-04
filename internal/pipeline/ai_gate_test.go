package pipeline

import (
	"context"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gateMetric reads one bell_ai_gate_total series (testutil would drag an
// extra transitive dep into go.sum; the dto reader is already required by
// client_golang).
func gateMetric(action, decision string) float64 {
	var m dto.Metric
	if err := metrics.AIGate.WithLabelValues(action, decision).Write(&m); err != nil {
		return -1
	}
	return m.GetCounter().GetValue()
}

// fakeDecision is a scripted tier-1 analyzer: it returns canned tags.
type fakeDecision struct {
	choice string
	conf   string
	err    error
}

func (f *fakeDecision) Name() string { return "decision/fake" }
func (f *fakeDecision) Tier() int    { return 1 }
func (f *fakeDecision) Analyze(_ context.Context, _ *bellapi.Event) (bellapi.Enrichment, error) {
	if f.err != nil {
		return bellapi.Enrichment{}, f.err
	}
	return bellapi.Enrichment{Tags: map[string]string{
		"ai_decision":            f.choice,
		"ai_decision_confidence": f.conf,
	}}, nil
}

type recordingHub struct{ events []map[string]any }

func (h *recordingHub) Publish(kind string, payload any) {
	if kind == "ai_gate" {
		h.events = append(h.events, payload.(map[string]any))
	}
}

func gateEvent() *bellapi.Event {
	return &bellapi.Event{ID: "e1", Source: "s", Type: "t", Severity: "warning",
		Title: "tv", DedupKey: "s/t/r"}
}

func TestGateInertWhenDisabled(t *testing.T) {
	hub := &recordingHub{}
	g := NewAIGate("suppress", config.AIGates{Enabled: false, Suppress: true, Shadow: true},
		&fakeDecision{choice: "false_alarm", conf: "0.95"}, hub)
	d, err := g.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop)
	assert.Empty(t, hub.events) // inert: not even audited
}

func TestGateSuppressExecutesWhenEnabled(t *testing.T) {
	hub := &recordingHub{}
	g := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: false, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.95"}, hub)
	d, err := g.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err)
	assert.True(t, d.Drop, "a high-confidence false_alarm must be suppressed")
	assert.Contains(t, d.Reason, "suppressed")
	require.Len(t, hub.events, 1)
	assert.Equal(t, "suppressed", hub.events[0]["decision"])
}

func TestGateShadowRecordsWithoutExecuting(t *testing.T) {
	hub := &recordingHub{}
	g := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: true, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.95"}, hub)
	d, err := g.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "shadow mode must never drop")
	require.Len(t, hub.events, 1)
	assert.Equal(t, "shadow", hub.events[0]["decision"])
	assert.Equal(t, int64(1), g.Stats().Shadowed)
	assert.Equal(t, int64(1), g.Stats().Suppressed, "shadow still counts the would-be action")
}

func TestGateLowConfidencePasses(t *testing.T) {
	g := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: false, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.55"}, nil)
	d, err := g.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop)
	assert.Equal(t, int64(1), g.Stats().Passed)
}

func TestGateFailOpenOnAnalyzerError(t *testing.T) {
	errBefore := gateMetric("suppress", "error")
	g := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: false},
		&fakeDecision{err: assert.AnError}, nil)
	d, err := g.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err, "an analyzer error must never surface as a gate failure")
	assert.False(t, d.Drop, "fail-open: AI outage cannot eat alerts")
	assert.Equal(t, int64(1), g.Stats().Errors)
	// rail 5: the failure lands in bell_ai_gate_total with the error label
	// (not mislabeled "pass" — the audit decision parser matches "error:")
	assert.Equal(t, errBefore+1, gateMetric("suppress", "error"))
}

func TestGateMetricsCountEveryDecision(t *testing.T) {
	// bell_ai_gate_total is a package-global counter shared across tests —
	// assert deltas, never absolutes.
	before := map[string]float64{
		"shadow":     gateMetric("suppress", "shadow"),
		"suppressed": gateMetric("suppress", "suppressed"),
		"passed":     gateMetric("suppress", "passed"),
	}

	hub := &recordingHub{}
	shadow := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: true, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.95"}, hub)
	_, _ = shadow.Process(context.Background(), gateEvent(), nil)
	assert.Equal(t, before["shadow"]+1, gateMetric("suppress", "shadow"))

	exec := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: false, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.95"}, nil)
	_, _ = exec.Process(context.Background(), gateEvent(), nil)
	assert.Equal(t, before["suppressed"]+1, gateMetric("suppress", "suppressed"))

	low := NewAIGate("suppress", config.AIGates{Enabled: true, Suppress: true, Shadow: false, MinConfidence: 0.8},
		&fakeDecision{choice: "false_alarm", conf: "0.55"}, nil)
	_, _ = low.Process(context.Background(), gateEvent(), nil)
	assert.Equal(t, before["passed"]+1, gateMetric("suppress", "passed"))
}

func TestGateAggregateAndDispatch(t *testing.T) {
	hub := &recordingHub{}
	agg := NewAIGate("aggregate", config.AIGates{Enabled: true, Aggregate: true, MinConfidence: 0.8},
		&fakeDecision{choice: "same_cause", conf: "0.9"}, hub)
	ev := gateEvent()
	d, err := agg.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Drop)
	assert.Equal(t, "true", ev.Tags["ai_aggregated"])

	disp := NewAIGate("dispatch", config.AIGates{Enabled: true, Dispatch: true, MinConfidence: 0.8},
		&fakeDecision{choice: "fast_lane", conf: "0.9"}, hub)
	d, err = disp.Process(context.Background(), gateEvent(), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "dispatch tags, it never drops")
}

func TestGateStages(t *testing.T) {
	sup := NewAIGate("suppress", config.AIGates{}, nil, nil)
	agg := NewAIGate("aggregate", config.AIGates{}, nil, nil)
	assert.Equal(t, bellapi.StagePostRoute, sup.Stage(), "suppress runs after silence/dedup/cooldown")
	assert.Equal(t, bellapi.StagePreDispatch, agg.Stage())
}
