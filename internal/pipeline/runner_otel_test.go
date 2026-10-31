package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// ADR-032 端到端：analyzer 降级 → 事件照常通知 → 通知行携带 ai_status 标注；
// ADR-033：OTel 开启时同一通知行携带 trace_id，管道 span 树真实落盘。
func TestRunnerNotificationCarriesDegradationAndTrace(t *testing.T) {
	rec := newRecorder(t)

	rig := newRig(t, offlineRule())
	flaky := &fakeAnalyzer{name: "flaky", tier: 2, err: errors.New("endpoint down")}
	var got *store.Notification
	rig.runner = NewRunner(Config{
		Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour,
		AI: AIConfig{Analyzers: []bellapi.Analyzer{flaky}, DailyBudget: 10, CacheTTL: -1},
		OnNotify: func(_ context.Context, n *store.Notification, _ *bellapi.Event, _ *rule.Rule) {
			got = n
		},
	})

	ctx, span := otel.Tracer("test").Start(context.Background(), "parent")
	ev := offlineEvent(rig.now)
	require.NoError(t, rig.db.InsertEvent(ctx, ev))
	rig.runner.Handle(ctx, ev)
	span.End()

	require.NotNil(t, got, "L2 挂了通知也必须照发（不阻塞铁律）")
	assert.Contains(t, got.AIStatus, "flaky:error", "通知行携带降级标注")
	assert.NotEmpty(t, got.TraceID, "通知行携带 trace id")

	// the persisted notification row keeps both fields
	rows, err := rig.db.ListNotifications(ctx, store.NotificationFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].AIStatus, "flaky:error")
	assert.Equal(t, got.TraceID, rows[0].TraceID)

	// span tree: pipeline span shares the caller's trace; the analyzer span
	// hangs under the enrich gate span with its name + result attributes
	spans := rec.exported()
	var pipe, analyzer sdktrace.ReadOnlySpan
	for _, s := range spans {
		switch s.Name() {
		case "bell.pipeline":
			pipe = s
		case "bell.ai.analyzer":
			analyzer = s
		}
	}
	require.NotNil(t, pipe, "bell.pipeline span 必须存在")
	require.NotNil(t, analyzer, "analyzer span 必须存在")
	assert.Equal(t, span.SpanContext().TraceID(), pipe.SpanContext().TraceID(),
		"管道 span 挂在调用方 trace 上")
	assert.Equal(t, pipe.SpanContext().TraceID(), analyzer.SpanContext().TraceID(),
		"analyzer span 与管道同 trace")
	assert.Equal(t, got.TraceID, pipe.SpanContext().TraceID().String(),
		"通知行的 trace_id 与管道 span 一致")
	assertAttr(t, analyzer, "bell.analyzer", "flaky")
	assertAttr(t, analyzer, "bell.ai.result", "error")
}

func TestRunnerAIStatusAccessor(t *testing.T) {
	rig := newRig(t, offlineRule())
	// no analyzers mounted → empty but well-formed snapshot
	snap := rig.runner.AIStatus()
	assert.False(t, snap.Degraded)
	assert.Empty(t, snap.Analyzers)

	flaky := &fakeAnalyzer{name: "flaky", err: errors.New("down")}
	rig.runner = NewRunner(Config{
		Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour,
		AI: AIConfig{Analyzers: []bellapi.Analyzer{flaky}, DailyBudget: 5, CacheTTL: -1},
	})
	ev := offlineEvent(rig.now)
	ev.DedupKey = "status-key"
	require.NoError(t, rig.db.InsertEvent(context.Background(), ev))
	rig.runner.Handle(context.Background(), ev)

	snap = rig.runner.AIStatus()
	require.Len(t, snap.Analyzers, 1)
	assert.Equal(t, "flaky", snap.Analyzers[0].Name)
	assert.True(t, snap.Degraded)
}

func assertAttr(t *testing.T, s sdktrace.ReadOnlySpan, key, want string) {
	t.Helper()
	for _, kv := range s.Attributes() {
		if string(kv.Key) == key {
			assert.Equal(t, want, kv.Value.AsString(), "attr %s", key)
			return
		}
	}
	t.Errorf("span %s has no attribute %s", s.Name(), key)
}

// ── shared OTel test plumbing ─────────────────────────────────────────

type recorder struct {
	spans []sdktrace.ReadOnlySpan
}

func (r *recorder) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	r.spans = append(r.spans, spans...)
	return nil
}

func (r *recorder) Shutdown(context.Context) error { return nil }

func (r *recorder) exported() []sdktrace.ReadOnlySpan { return r.spans }

// newRecorder installs an in-memory global tracer provider for the current
// test and swaps in a fresh provider afterwards (global cannot be unset).
func newRecorder(t *testing.T) *recorder {
	t.Helper()
	rec := &recorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(sdktrace.NewTracerProvider())
	})
	return rec
}
