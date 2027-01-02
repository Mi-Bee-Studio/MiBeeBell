package pipeline

// 覆盖率提升批次（v0.3.2）：门阶段访问器、构造默认值、窗口解析、
// 升级服务 Sweep/Run、冷却延迟投递、共享状态访问器、注册表、断路器状态机。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func liftOpenDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "plift.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

// ── 窗口解析（表驱动，正常/边界/异常三态） ──────────────────────────────

func TestParseHMTable(t *testing.T) {
	ok := []struct {
		in   string
		want int
	}{
		{"08:00", 480}, {"23:59", 1439}, {" 07:05 ", 425}, {"00:00", 0},
	}
	for _, c := range ok {
		got, err := parseHM(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
	}
	bad := []string{"", "8", "24:00", "07:60", "x:00", "07:x", "07:0a"}
	for _, s := range bad {
		_, err := parseHM(s)
		assert.Error(t, err, s)
	}
}

func TestParseDailyWindow(t *testing.T) {
	s, e, err := parseDailyWindow("23:00-07:00")
	require.NoError(t, err)
	assert.Equal(t, 1380, s)
	assert.Equal(t, 420, e)

	_, _, err = parseDailyWindow("nodash")
	assert.Error(t, err)
	_, _, err = parseDailyWindow("25:00-07:00")
	assert.Error(t, err)
	_, _, err = parseDailyWindow("07:00-xx")
	assert.Error(t, err)
}

// ── 各门 Stage()/Name() 访问器与构造默认值 ──────────────────────────────

func TestGateStagesAndNames(t *testing.T) {
	cases := []struct {
		p     bellapi.Processor
		name  string
		stage bellapi.Stage
	}{
		{newSilenceGate(nil, nil, nil), "silence", bellapi.StagePostRoute},
		{newDedupGate(nil, nil), "dedup", bellapi.StagePostRoute},
		{newCooldownGate(nil, nil, nil), "cooldown", bellapi.StagePostRoute},
		{newPersistFilter(0, 0, nil), "persist_filter", bellapi.StagePostRoute},
		{newInhibitionGate(nil, nil, nil), "inhibition", bellapi.StagePostRoute},
		{newEWMATagger(0, nil), "ewma_tagger", bellapi.StagePreRoute},
		{newSimAgg(0, 0), "simagg", bellapi.StagePreDispatch},
		{newCommonCause(0, 0), "common_cause", bellapi.StagePreDispatch},
		{newDependencySuppress(0), "dependency_suppress", bellapi.StagePreDispatch},
		{newEnrichGate(AIConfig{}), "enrich", bellapi.StagePreDispatch},
	}
	for _, c := range cases {
		assert.Equal(t, c.name, c.p.Name())
		assert.Equal(t, c.stage, c.p.Stage(), c.name)
	}
}

func TestGateConstructorDefaults(t *testing.T) {
	pf := newPersistFilter(0, -1, nil)
	assert.Equal(t, 10*time.Minute, pf.window)
	assert.Equal(t, 1, pf.defltN)

	sa := newSimAgg(0, 2)
	assert.Equal(t, time.Minute, sa.window)
	assert.Equal(t, 0.85, sa.threshold, "threshold 越界回落默认")

	cc := newCommonCause(-time.Minute, -3)
	assert.Equal(t, time.Minute, cc.window)
	assert.Equal(t, 3, cc.threshold)

	ew := newEWMATagger(1.5, nil)
	assert.InDelta(t, 0.3, ew.alpha, 1e-9, "alpha 越界回落 0.3")

	ds := newDependencySuppress(-1)
	assert.Equal(t, 5*time.Minute, ds.window)

	eg := newEnrichGate(AIConfig{})
	assert.Equal(t, 10*time.Minute, eg.cfg.CacheTTL)
	assert.Equal(t, DefaultBreakerThreshold, eg.cfg.BreakerThreshold)
	assert.Equal(t, DefaultBreakerCooldown, eg.cfg.BreakerCooldown)
}

// ── 静音门的 @命名区间与绝对/日窗口 ─────────────────────────────────────

func TestSilenceGateActive(t *testing.T) {
	g := newSilenceGate(nil, nil, nil)
	now := time.Date(2027, 1, 2, 23, 30, 0, 0, time.FixedZone("CST", 8*3600))

	// 绝对窗口覆盖
	abs := store.Silence{StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}
	assert.True(t, g.active(abs, now, nil))

	// 日窗口（跨午夜）覆盖
	daily := store.Silence{CronExpr: "23:00-07:00"}
	assert.True(t, g.active(daily, now, nil))

	// 非法日窗口 → false
	assert.False(t, g.active(store.Silence{CronExpr: "bad"}, now, nil))

	// @命名区间：命中与未命中。区间必须带显式时区——muteinterval.Active 在
	// tz 为空时回落 time.Local，UTC runner 上 CST 23:30 不在 23:00-07:00 窗口内。
	ivs := []store.MuteInterval{{Name: "night", CronExpr: "23:00-07:00", Timezone: "Asia/Shanghai"}}
	assert.True(t, g.active(store.Silence{CronExpr: "@night"}, now, ivs))
	assert.False(t, g.active(store.Silence{CronExpr: "@unknown"}, now, ivs))
}

// ── 冷却门 dropOrDefer 分支 ──────────────────────────────────────────────

func TestCooldownDropOrDeferBranches(t *testing.T) {
	g := newCooldownGate(nil, slog.Default(), nil)

	// db nil → 直接 drop
	d, err := g.dropOrDefer(context.Background(),
		&bellapi.Event{DedupKey: "k", Source: "s"}, &rule.Rule{ID: 1},
		time.Now().Add(time.Minute), "cooldown")
	require.NoError(t, err)
	assert.True(t, d.Drop)

	// db 查询失败（已关闭）→ fail open 不 drop
	db := liftOpenDB(t)
	g2 := newCooldownGate(db, slog.Default(), nil)
	require.NoError(t, db.Close())
	d2, err2 := g2.dropOrDefer(context.Background(),
		&bellapi.Event{DedupKey: "k2", Source: "s"}, &rule.Rule{ID: 1},
		time.Now(), "cooldown")
	require.NoError(t, err2)
	assert.False(t, d2.Drop, "查态失败必须 fail open")
}

// ── 升级服务 ─────────────────────────────────────────────────────────────

func TestEscalationSweepAndRun(t *testing.T) {
	db := liftOpenDB(t)
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	svc := NewService(db, nil, func() time.Time { return base })

	var fired []store.Escalation
	svc.OnFire = func(_ context.Context, e store.Escalation) { fired = append(fired, e) }

	// 无到期 → 空扫
	require.NoError(t, svc.Sweep(context.Background()))
	assert.Empty(t, fired)

	// 计划一个已到期的升级（escalations 外键挂 notifications，先插宿主行）
	now := time.Now()
	ev := &bellapi.Event{ID: "ev-esc-1", Source: "t", Type: "err", Severity: bellapi.SeverityError,
		Title: "e1", DedupKey: "dedup-1", FiredAt: now}
	require.NoError(t, db.InsertEvent(context.Background(), ev))
	require.NoError(t, db.InsertNotification(context.Background(), &store.Notification{
		ID: "n-1", EventID: ev.ID, Severity: bellapi.SeverityError, Title: "e1", Body: "b",
	}))
	// Schedule 一个已到期的升级（after 为负 = 过期）
	require.NoError(t, svc.Schedule(context.Background(), "n-1", "dedup-1", -time.Minute))
	// 未到期的第二条挂同一通知即可（FK 满足）
	require.NoError(t, svc.Schedule(context.Background(), "n-1", "dedup-2", time.Hour))
	require.NoError(t, svc.Sweep(context.Background()))
	require.Len(t, fired, 1)
	assert.Equal(t, "n-1", fired[0].NotificationID)

	// 已触发的不再重复触发
	require.NoError(t, svc.Sweep(context.Background()))
	assert.Len(t, fired, 1)

	// Run：极小间隔 + 取消 ctx → 正常返回
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx, time.Millisecond); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未随 ctx 取消返回")
	}
}

// ── 冷却延迟投递 ─────────────────────────────────────────────────────────

func TestRunDeferredAndSweepNilSafe(t *testing.T) {
	r := NewRunner(Config{})
	assert.NotNil(t, r.State(), "Runner 应暴露共享状态")

	// store 为 nil 时 Sweep 是 no-op
	require.NoError(t, r.SweepDeferred(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.RunDeferred(ctx, time.Millisecond); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunDeferred 未随 ctx 取消返回")
	}
}

// ── 共享状态访问器 ───────────────────────────────────────────────────────

func TestStateAccessors(t *testing.T) {
	st := NewState(nil)
	assert.False(t, st.Clock().IsZero(), "clock 为 nil 应回落 time.Now")

	// arrival：有 CreatedAt 用 CreatedAt，否则回退 FiredAt
	ca := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	fa := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	assert.Equal(t, ca, arrival(&bellapi.Event{CreatedAt: ca, FiredAt: fa}))
	assert.Equal(t, fa, arrival(&bellapi.Event{FiredAt: fa}))

	// 规则绑定往返
	rl := &rule.Rule{ID: 7, Name: "r"}
	assert.Nil(t, st.Rule())
	st.SetRule(rl)
	assert.Same(t, rl, st.Rule())
	assert.Equal(t, bellapi.RuleState{}, st.RuleState(7), "cooldown 直读库，恒零值")

	// ring 裁剪到 max
	for i := 0; i < 4200; i++ {
		st.Append(&bellapi.Event{ID: fmt.Sprintf("e%d", i)})
	}
	st.mu.Lock()
	n := len(st.events)
	st.mu.Unlock()
	assert.LessOrEqual(t, n, st.max)
}

// ── 注册表 ───────────────────────────────────────────────────────────────

type liftProc struct{ name string }

func (p liftProc) Name() string { return p.name }
func (p liftProc) Stage() bellapi.Stage {
	return bellapi.StagePreRoute
}

func (p liftProc) Process(_ context.Context, _ *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	return bellapi.Decision{}, nil
}

func TestRegistryDuplicatePanics(t *testing.T) {
	p := liftProc{name: "lift-test-proc"}
	RegisterIfAbsent(p)
	got, ok := Lookup("lift-test-proc")
	require.True(t, ok)
	assert.Equal(t, p.Name(), got.Name())
	assert.Contains(t, Names(), "lift-test-proc")

	assert.Panics(t, func() { Register(p) }, "重名注册必须 panic")
}

// ── 默认链 ───────────────────────────────────────────────────────────────

func TestDefaultChainsCopies(t *testing.T) {
	pre, post, preDispt := DefaultChains()
	require.NotEmpty(t, pre)
	require.NotEmpty(t, post)
	require.NotEmpty(t, preDispt)

	// 返回的是副本：改动不影响内部默认
	pre[0] = "tampered"
	pre2, _, _ := DefaultChains()
	assert.NotEqual(t, "tampered", pre2[0])
}

// ── 断路器状态机 ─────────────────────────────────────────────────────────

type liftAnalyzer struct {
	name string
	err  error
}

func (a liftAnalyzer) Name() string { return a.name }
func (a liftAnalyzer) Tier() int    { return 1 }

func (a liftAnalyzer) Analyze(_ context.Context, _ *bellapi.Event) (bellapi.Enrichment, error) {
	return bellapi.Enrichment{}, a.err
}

func TestFailureReasonClasses(t *testing.T) {
	assert.Equal(t, "timeout", failureReason(context.DeadlineExceeded))
	assert.Equal(t, "panic", failureReason(errors.New("panic: boom")))
	assert.Equal(t, "error", failureReason(errors.New("boom")))
}

func TestEnrichBreakerStateMachine(t *testing.T) {
	now := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	eg := newEnrichGate(AIConfig{Clock: func() time.Time { return now }})
	a := liftAnalyzer{name: "lift-ai", err: errors.New("boom")}

	// 阈值以下（threshold-1 次）不开闸
	for i := 0; i < eg.cfg.BreakerThreshold-1; i++ {
		opened := eg.recordFailure(a, "error", errors.New("boom"), now)
		assert.False(t, opened, "未达阈值不应开闸")
	}
	// 第 threshold 次失败 → 开闸
	assert.True(t, eg.recordFailure(a, "error", errors.New("boom"), now))
	// 开闸期间 beforeCall 拒绝
	assert.True(t, eg.beforeCall(a, now), "开闸期应拦截调用")
	// 冷却期满 → 半开允许探测
	assert.False(t, eg.beforeCall(a, now.Add(eg.cfg.BreakerCooldown+time.Second)))
	// 半开探针失败 → 立即再开
	assert.True(t, eg.recordFailure(a, "error", errors.New("boom"), now.Add(eg.cfg.BreakerCooldown)))
}
