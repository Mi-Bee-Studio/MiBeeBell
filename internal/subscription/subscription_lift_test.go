package subscription

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// New 的零值兜底：无 logger/loc/clock 时取合理默认值；SetLocale 热更新
// 时区与语言（nil/空串保持原值）。
func TestNewDefaultsAndSetLocale(t *testing.T) {
	svc := New(Config{})
	assert.NotNil(t, svc.logger, "logger 兜底 slog.Default")
	assert.Equal(t, time.Local, svc.loc, "loc 兜底本地时区")
	assert.NotNil(t, svc.clock, "clock 兜底 time.Now")
	assert.Empty(t, svc.lang)
	assert.Nil(t, svc.disp, "无 dispatcher 是合法形态（直连渠道发送）")

	svc.SetLocale(cst, "en-US")
	assert.Equal(t, cst, svc.loc)
	assert.Equal(t, "en-US", svc.lang)
	svc.SetLocale(nil, "")
	assert.Equal(t, cst, svc.loc, "nil loc 保持原值")
	assert.Equal(t, "en-US", svc.lang, "空串 lang 保持原值")
}

// 无 DB 的服务：Flush 是 no-op；@ 引用 fail-open（绝不吞告警）。
func TestServiceWithoutDBDegradesGracefully(t *testing.T) {
	svc := New(Config{Location: cst, Clock: func() time.Time { return at("12:00") }})
	assert.NoError(t, svc.Flush(context.Background()), "无 DB 的 Flush 是 no-op")

	sub, now := svc.resolveQuiet(context.Background(), store.Subscription{QuietHours: "@night"})
	assert.Empty(t, sub.QuietHours, "无 DB 时 @ 引用 fail-open")
	assert.Equal(t, at("12:00").In(cst), now)
}

// metricOutcome 只把 dropped 翻译成监控标签，其余原样。
func TestMetricOutcomeLabels(t *testing.T) {
	assert.Equal(t, "dropped", metricOutcome(store.RecipientDropped))
	assert.Equal(t, store.RecipientHeld, metricOutcome(store.RecipientHeld))
	assert.Equal(t, store.RecipientQueued, metricOutcome(store.RecipientQueued))
}

// windowLabel 把 "23:00-07:00" 渲染成排版破折号形态；坏窗口返回空串。
func TestWindowLabelFormats(t *testing.T) {
	assert.Equal(t, "23:00–07:00", windowLabel("23:00-07:00"))
	assert.Equal(t, "09:05–17:00", windowLabel(" 9:05 - 17:00 "))
	assert.Empty(t, windowLabel("garbage"))
	assert.Empty(t, windowLabel(""))
}

// BuildSummary 的 loc=nil 兜底（UTC 渲染）与空 Source 行（无来源后缀）。
func TestBuildSummaryNilLocationAndEmptySource(t *testing.T) {
	held := []store.HeldItem{{
		ID: 1, NotificationID: "n1", DedupKey: "k1", Severity: "error", Title: "磁盘 85%",
		CreatedAt: time.Date(2026, 11, 9, 23, 30, 0, 0, time.UTC),
	}}
	msg := BuildSummary(store.Subscription{QuietHours: "23:00-07:00"}, held, "zh-CN", nil)
	assert.Contains(t, msg.Body, "· 23:30 [错误] 磁盘 85%", "loc=nil 时按 UTC 渲染时刻")
	assert.NotContains(t, msg.Body, "）", "空 Source 不带来源后缀")
	assert.Equal(t, "🌙 免打扰汇总（23:00–07:00）：1 条", msg.Title)
	assert.Equal(t, "error", msg.Severity)
}

// resolveQuiet 的 @interval 展开：命中、时区覆盖、例外日、坏时区、未知引用。
func TestResolveQuietWithMuteInterval(t *testing.T) {
	db, svc, clk := setup(t)
	ctx := context.Background()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	iv := &store.MuteInterval{Name: "night", CronExpr: "22:00-07:00", Timezone: "Asia/Shanghai"}
	require.NoError(t, db.InsertMuteInterval(ctx, iv))

	// 命中：窗口换成 interval 的 cron，now 落在 interval 的时区
	clk.set(at("12:00"))
	sub, now := svc.resolveQuiet(ctx, store.Subscription{QuietHours: "@night"})
	assert.Equal(t, "22:00-07:00", sub.QuietHours)
	assert.Equal(t, shanghai, now.Location(), "interval 时区生效")

	// 例外日：当天没有免打扰窗口
	iv.Exceptions = []string{now.Format("2006-01-02")}
	require.NoError(t, db.UpdateMuteInterval(ctx, iv))
	sub, _ = svc.resolveQuiet(ctx, store.Subscription{QuietHours: "@night"})
	assert.Empty(t, sub.QuietHours, "例外日 fail-open")

	// 坏时区：退回服务时区，窗口照换
	iv.Timezone = "Not/AZone"
	iv.Exceptions = nil
	require.NoError(t, db.UpdateMuteInterval(ctx, iv))
	sub, now = svc.resolveQuiet(ctx, store.Subscription{QuietHours: "@night"})
	assert.Equal(t, "22:00-07:00", sub.QuietHours)
	assert.Equal(t, cst, now.Location(), "坏时区退回服务时区")

	// 未知引用：fail-open 清空
	sub, _ = svc.resolveQuiet(ctx, store.Subscription{QuietHours: "@ghost"})
	assert.Empty(t, sub.QuietHours)

	// 非 @ 引用：原样透传
	sub, _ = svc.resolveQuiet(ctx, store.Subscription{QuietHours: "23:00-07:00"})
	assert.Equal(t, "23:00-07:00", sub.QuietHours)
}

// Reload 在库不可读（已关闭）时上抛错误。
func TestReloadErrorOnClosedDB(t *testing.T) {
	db, svc, _ := setup(t)
	require.NoError(t, svc.Reload(context.Background()))
	require.Len(t, svc.Subscriptions(), 0)
	require.NoError(t, db.Close())
	require.Error(t, svc.Reload(context.Background()), "库关闭后 Reload 必须报错")
}

// Run 的 interval<=0 兜底（取 FlushInterval），ctx 取消即返回。
func TestRunDefaultIntervalWhenZero(t *testing.T) {
	_, svc, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { svc.Run(ctx, 0); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run(interval=0) 未随 ctx 取消返回")
	}
}

// BuildTarget：渠道配置不是合法 JSON 时报配置错误。
func TestBuildTargetBadConfigJSON(t *testing.T) {
	db, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "broken-json", Type: "test_subcap", ConfigJSON: `not-json`, Enabled: true}))
	_, err := BuildTarget(ctx, db, store.Subscription{Channel: "broken-json"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config")
}

// 无 dispatcher 的服务：汇总直连订阅者的渠道发送（BuildTarget + Send），
// 不经过 dispatcher 队列也必须送达。
func TestFlushWithoutDispatcherSendsDirectly(t *testing.T) {
	db, _, clk := setup(t)
	// 独立服务：不挂 dispatcher
	svc := New(Config{DB: db, Location: cst, Lang: "zh-CN", Clock: clk.now})
	addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Overrides = "夜班", "23:00-07:00", map[string]string{"topic": "night"}
	}))
	require.NoError(t, svc.Reload(context.Background()))

	clk.set(at("02:00"))
	ev := &bellapi.Event{Source: "nvr", Severity: "error", Title: "NVR 离线", DedupKey: "k-direct"}
	svc.Expand(context.Background(), notify(t, db, ev, at("02:00")), ev)

	clk.set(at("07:01"))
	require.NoError(t, svc.Flush(context.Background()))
	msgs, topics := sent()
	require.Len(t, msgs, 1, "无 dispatcher 也必须把汇总送到订阅者自己的地址")
	assert.Equal(t, []string{"night"}, topics)
	assert.Contains(t, msgs[0].Body, "NVR 离线")
}

// 无 dispatcher 且渠道发送失败：send 的错误原样上抛给 Flush（保留重试）。
func TestFlushWithoutDispatcherSendFailureRetained(t *testing.T) {
	db, _, clk := setup(t)
	svc := New(Config{DB: db, Location: cst, Lang: "zh-CN", Clock: clk.now})
	addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Overrides = "坏地址", "23:00-07:00", map[string]string{"topic": "broken"}
	}))
	require.NoError(t, svc.Reload(context.Background()))

	clk.set(at("02:00"))
	ev := &bellapi.Event{Source: "nvr", Severity: "error", Title: "x", DedupKey: "k-bad"}
	svc.Expand(context.Background(), notify(t, db, ev, at("02:00")), ev)

	clk.set(at("07:01"))
	require.NoError(t, svc.Flush(context.Background()), "发送失败不炸 sweep")
	ids, err := db.SubscriptionsWithHeld(context.Background())
	require.NoError(t, err)
	assert.Len(t, ids, 1, "失败的下个 sweep 重试（未过最大保留期）")
}
