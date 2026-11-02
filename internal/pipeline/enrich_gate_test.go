package pipeline

import (
	"context"
	"errors"
	"fmt"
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
	// ADR-032: failure degrades to "contributes nothing" AND is annotated
	assert.True(t, d.Modified, "降级标注本身即修改")
	assert.Contains(t, ev.Body, "原始正文", "原文保留")
	assert.Equal(t, "fa:error", ev.Tags["ai_degraded"])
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
// consume budget themselves. Layered semantics (ADR-031): tier-1 triage and
// tier-2 summary BOTH run and merge — neither shadows the other.
func TestEnrichGateTier1ExemptFromBudget(t *testing.T) {
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	clock, _ := fakeClock(base)
	local := &fakeAnalyzer{name: "local", tier: 1, enr: bellapi.Enrichment{Tags: map[string]string{"ai_decision": "needs_attention"}}}
	cloud := &fakeAnalyzer{name: "cloud", tier: 2, enr: bellapi.Enrichment{Summary: "云摘要"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud}, DailyBudget: 1, CacheTTL: -1, Clock: clock})

	// call 1: layered — local runs free, cloud runs and burns the single slot
	ev1 := withKey("dk-a")
	_, err := g.Process(context.Background(), ev1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, local.calls)
	assert.Equal(t, 1, cloud.calls, "layered: cloud reached alongside tier-1")
	assert.Contains(t, ev1.Tags, "ai_decision")
	assert.Contains(t, ev1.Body, "云摘要", "tier-2 summary merged in")

	// call 2 (new cluster): budget exhausted — cloud skipped, local keeps answering
	ev2 := withKey("dk-b")
	_, err = g.Process(context.Background(), ev2, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, local.calls, "tier-1 free after breaker trips")
	assert.Equal(t, 1, cloud.calls, "tier-2 blocked by breaker")
	assert.Contains(t, ev2.Tags, "ai_decision")
	assert.NotContains(t, ev2.Body, "云摘要")

	// budget 0 = tier-2 fully off, tier-1 unaffected
	g0 := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud}, DailyBudget: 0, CacheTTL: -1, Clock: clock})
	ev3 := withKey("dk-c")
	_, err = g0.Process(context.Background(), ev3, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, local.calls)
	assert.Equal(t, 1, cloud.calls)
	assert.Contains(t, ev3.Tags, "ai_decision", "budget 0 must not disable the free tier")
}

// 分层合并：L1 分诊（severity/tags）与 L2 摘要（summary/tags）在同一次
// enrich 里合并；同簇缓存命中后不再调用任何 analyzer。
func TestEnrichGateMergesTier1AndTier2(t *testing.T) {
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	clock, _ := fakeClock(base)
	local := &fakeAnalyzer{name: "l1", tier: 1, enr: bellapi.Enrichment{
		SeverityHint: "warning", Tags: map[string]string{"ai_decision": "ok"}}}
	cloud := &fakeAnalyzer{name: "l2", tier: 2, enr: bellapi.Enrichment{
		Summary: "夜间误报摘要", Tags: map[string]string{"cause": "false_positive"}}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud},
		DailyBudget: 10, CacheTTL: time.Minute, Clock: clock})

	ev := baseEvent() // critical
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Modified)
	assert.Equal(t, "warning", ev.Severity, "L1 降级建议生效")
	assert.Equal(t, "critical", ev.Tags["ai_severity_from"])
	assert.True(t, strings.HasPrefix(ev.Body, "夜间误报摘要"), "L2 summary 前置")
	assert.Equal(t, "false_positive", ev.Tags["cause"], "L2 tags 合并")
	assert.Equal(t, "ok", ev.Tags["ai_decision"], "L1 tags 保留")

	// 同簇第二事件：缓存命中，零新调用
	_, _ = g.Process(context.Background(), baseEvent(), nil)
	assert.Equal(t, 1, local.calls)
	assert.Equal(t, 1, cloud.calls)
}

// slowAnalyzer declares its own call ceiling via the optional TimeoutAware
// interface (cloud providers need it: OpenRouter-class latency ≫ 2s).
type slowAnalyzer struct {
	fakeAnalyzer
	timeout time.Duration
	delay   time.Duration
}

func (s *slowAnalyzer) Timeout() time.Duration { return s.timeout }
func (s *slowAnalyzer) Analyze(ctx context.Context, ev *bellapi.Event) (bellapi.Enrichment, error) {
	select {
	case <-time.After(s.delay):
		s.mu.Lock()
		s.calls++
		s.mu.Unlock()
		return s.enr, nil
	case <-ctx.Done():
		return bellapi.Enrichment{}, ctx.Err()
	}
}

func TestEnrichGateRespectsDeclaredTimeout(t *testing.T) {
	a := &slowAnalyzer{fakeAnalyzer: fakeAnalyzer{name: "slow", tier: 2,
		enr: bellapi.Enrichment{Summary: "迟到的摘要"}}, timeout: 5 * time.Second, delay: 2300 * time.Millisecond}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10, CacheTTL: -1})
	ev := baseEvent()
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Modified, "声明了 5s 上限的 analyzer，2.3s 的调用不该被 2s 默认值掐死")
	assert.Contains(t, ev.Body, "迟到的摘要")

	// 不声明 Timeout 的 analyzer 仍受 2s 铁律约束（超时 → 降级 + 标注）
	noDecl := &slowAnalyzer{fakeAnalyzer: fakeAnalyzer{name: "nodecl", tier: 2,
		enr: bellapi.Enrichment{Summary: "不应出现"}}, delay: 2300 * time.Millisecond}
	g2 := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{noDecl}, DailyBudget: 10, CacheTTL: -1})
	ev2 := baseEvent()
	d2, err := g2.Process(context.Background(), ev2, nil)
	require.NoError(t, err)
	assert.NotContains(t, ev2.Body, "不应出现", "未声明超时的 analyzer 默认 2s 降级")
	assert.Equal(t, "nodecl:timeout", ev2.Tags["ai_degraded"], "超时被归类标注")
	assert.True(t, d2.Modified)
}

func TestPipelineBudgetSumsDeclaredTimeouts(t *testing.T) {
	fast := &fakeAnalyzer{name: "f"} // 默认 2s
	declared := &slowAnalyzer{fakeAnalyzer: fakeAnalyzer{name: "s"}, timeout: 30 * time.Second}
	assert.Equal(t, 5*time.Second, Budget(5*time.Second, nil), "无 analyzer = 基础值")
	assert.Equal(t, 7*time.Second, Budget(5*time.Second, []bellapi.Analyzer{fast}))
	assert.Equal(t, 37*time.Second, Budget(5*time.Second, []bellapi.Analyzer{fast, declared}),
		"声明 30s 的云 analyzer 必须撑大外层预算，否则被静默钳制")
}

// setErr swaps the failure mode mid-test (breaker recovery drills).
func (f *fakeAnalyzer) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

// panicAnalyzer explodes on every call (ADR-032 isolation fixture).
type panicAnalyzer struct{ fakeAnalyzer }

func (p *panicAnalyzer) Analyze(_ context.Context, _ *bellapi.Event) (bellapi.Enrichment, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	panic("model exploded")
}

// ADR-032 不阻塞铁律第 1 条：单个 analyzer panic 只损失它自己的贡献，
// 事件照常通过、其余 analyzer 照常参与，且降级被标注（tag + 正文标记）。
func TestEnrichGatePanicIsolatedAndAnnotated(t *testing.T) {
	boom := &panicAnalyzer{fakeAnalyzer: fakeAnalyzer{name: "boom", tier: 1}}
	good := &fakeAnalyzer{name: "good", enr: bellapi.Enrichment{Summary: "好的摘要"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{boom, good},
		DailyBudget: 10, CacheTTL: -1})

	ev := baseEvent()
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err, "panic 绝不许打断事件流")
	assert.True(t, d.Modified, "降级标注本身就是一次修改")
	assert.Contains(t, ev.Body, "好的摘要", "健康的 analyzer 照常贡献")
	assert.Equal(t, "boom:panic", ev.Tags["ai_degraded"], "panic 分类标注")
	assert.Contains(t, ev.Body, "[AI增强降级] boom:panic", "正文携带人可读降级标记")
}

// 超时被归类为 timeout（不是笼统的 error），标注与状态可区分原因。
func TestEnrichGateTimeoutReasonClassified(t *testing.T) {
	slow := &slowAnalyzer{fakeAnalyzer: fakeAnalyzer{name: "slowcloud", tier: 2},
		timeout: 150 * time.Millisecond, delay: 2 * time.Second}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{slow},
		DailyBudget: 10, CacheTTL: -1})

	ev := baseEvent()
	start := time.Now()
	_, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), time.Second, "超时即降级，不许干等")

	st := g.Status()
	require.Len(t, st.Analyzers, 1)
	assert.Equal(t, "timeout", st.Analyzers[0].LastReason)
	assert.Equal(t, "slowcloud:timeout", ev.Tags["ai_degraded"])
}

// ADR-032 熔断生命周期：连续失败 3 次 → open（快速失败 + 自告警一次）→
// 冷却期满 half-open 试探 → 失败再 open（再告警）→ 成功 → closed。
func TestEnrichGateBreakerLifecycle(t *testing.T) {
	base := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC)
	clock, p := fakeClock(base)
	flaky := &fakeAnalyzer{name: "flaky", tier: 2, err: errors.New("endpoint down")}
	var alerts []string
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{flaky},
		DailyBudget: 100, CacheTTL: -1, Clock: clock,
		OnAnalyzerDegraded: func(name, reason string) { alerts = append(alerts, name+":"+reason) }})

	// 三连败 → 熔断打开，自告警恰好一次
	for i := 0; i < 3; i++ {
		ev := withKey(fmt.Sprintf("dk-%d", i))
		_, err := g.Process(context.Background(), ev, nil)
		require.NoError(t, err)
	}
	require.Len(t, alerts, 1)
	assert.Equal(t, "flaky:error", alerts[0])
	assert.Equal(t, 3, flaky.calls)
	st := g.Status()
	assert.True(t, st.BreakerOpen)
	assert.Equal(t, "breaker_open", st.Analyzers[0].State)
	assert.EqualValues(t, 1, st.Analyzers[0].BreakerOpens)

	// 熔断期内：不再触达 analyzer（快速失败），事件仍通过且带标注
	ev4 := withKey("dk-open")
	_, err := g.Process(context.Background(), ev4, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, flaky.calls, "open 状态直接跳过调用")
	assert.Equal(t, "flaky:breaker_open", ev4.Tags["ai_degraded"])

	// 冷却期满 → half-open 放一次试探；试探失败 → 重新 open + 再告警
	*p = base.Add(DefaultBreakerCooldown + time.Second)
	ev5 := withKey("dk-probe1")
	_, err = g.Process(context.Background(), ev5, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, flaky.calls, "half-open 试探恰好一次")
	require.Len(t, alerts, 2, "试探失败再次自告警")
	st = g.Status()
	assert.EqualValues(t, 2, st.Analyzers[0].BreakerOpens)

	// 再度冷却期满 → 试探成功 → closed，标注消失
	*p = base.Add(2*DefaultBreakerCooldown + 2*time.Second)
	flaky.setErr(nil)
	ev6 := withKey("dk-probe2")
	_, err = g.Process(context.Background(), ev6, nil)
	require.NoError(t, err)
	assert.Equal(t, 5, flaky.calls)
	st = g.Status()
	assert.False(t, st.BreakerOpen)
	assert.Equal(t, "ok", st.Analyzers[0].State)
	assert.Empty(t, ev6.Tags["ai_degraded"], "恢复后不再标注")
}

// 同簇缓存命中时，处于熔断状态的 analyzer 仍要在缓存路径上留下降级标注
// （缓存的成功不掩盖当前的故障）。
func TestEnrichGateCacheHitStillAnnotatesOpenBreaker(t *testing.T) {
	base := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC)
	clock, _ := fakeClock(base)
	good := &fakeAnalyzer{name: "good", enr: bellapi.Enrichment{Summary: "本地摘要"}}
	flaky := &fakeAnalyzer{name: "flaky", tier: 2, err: errors.New("down")}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{good, flaky},
		DailyBudget: 100, CacheTTL: time.Minute, Clock: clock})

	// 第一簇：good 成功（进缓存）、flaky 失败
	_, err := g.Process(context.Background(), withKey("k1"), nil)
	require.NoError(t, err)
	// 再来两簇把 flaky 打进熔断
	_, _ = g.Process(context.Background(), withKey("k2"), nil)
	_, _ = g.Process(context.Background(), withKey("k3"), nil)
	require.True(t, g.Status().BreakerOpen)

	// k1 同簇第二事件：缓存命中路径也要标注 flaky 熔断
	ev := withKey("k1")
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Modified)
	assert.Contains(t, ev.Tags["ai_degraded"], "flaky:breaker_open")
	assert.Contains(t, ev.Body, "本地摘要", "缓存的成功增强仍然生效")
}

// Status 快照：预算计数 + 状态推导（degraded 半开区间）一致性。
func TestEnrichGateStatusSnapshot(t *testing.T) {
	base := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC)
	clock, _ := fakeClock(base)
	local := &fakeAnalyzer{name: "a-local", tier: 1}
	cloud := &fakeAnalyzer{name: "b-cloud", tier: 2, enr: bellapi.Enrichment{Summary: "s"}}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud},
		DailyBudget: 2, CacheTTL: -1, Clock: clock})

	_, err := g.Process(context.Background(), withKey("s1"), nil)
	require.NoError(t, err)
	st := g.Status()
	assert.False(t, st.Degraded)
	assert.Equal(t, 2, st.DailyBudget)
	assert.Equal(t, 1, st.Tier2Used, "tier-2 调用计数")
	require.Len(t, st.Analyzers, 2)
	assert.Equal(t, "a-local", st.Analyzers[0].Name, "确定性排序") // 名字序
	// consecutive failures → degraded 状态
	local.setErr(errors.New("x"))
	_, _ = g.Process(context.Background(), withKey("s2"), nil)
	st = g.Status()
	assert.True(t, st.Degraded)
	assert.Equal(t, "degraded", st.Analyzers[0].State)
	assert.Equal(t, 1, st.Analyzers[0].ConsecutiveFails)
	assert.NotEmpty(t, st.Analyzers[0].LastError)
	assert.False(t, st.BreakerOpen, "一次失败不开熔断")
}

// 挂载即上报（ADR-032 可发现面）：分析器挂载但尚未被调用时，status 也必须
// 列出它们（零统计 ok 行）——健康卡从启动起可见，而非首事件后才出现。
func TestEnrichGateStatusListsMountedBeforeFirstCall(t *testing.T) {
	local := &fakeAnalyzer{name: "a-local", tier: 1}
	cloud := &fakeAnalyzer{name: "b-cloud", tier: 2}
	g := newEnrichGate(AIConfig{Analyzers: []bellapi.Analyzer{local, cloud}, DailyBudget: 9})

	st := g.Status()
	require.Len(t, st.Analyzers, 2, "未调用也要列出挂载的分析器")
	assert.Equal(t, "a-local", st.Analyzers[0].Name)
	assert.Equal(t, "ok", st.Analyzers[0].State)
	assert.Equal(t, 2, st.Analyzers[1].Tier)
	assert.False(t, st.Degraded)
	assert.Equal(t, 9, st.DailyBudget)

	// 首次失败后：同一行升级为 degraded（行合并而非重复）
	local.setErr(errors.New("down"))
	_, err := g.Process(context.Background(), withKey("st-mount"), nil)
	require.NoError(t, err)
	st = g.Status()
	require.Len(t, st.Analyzers, 2, "行合并，不重复")
	assert.Equal(t, "degraded", st.Analyzers[0].State)
	assert.Equal(t, 1, st.Analyzers[0].ConsecutiveFails)
}
