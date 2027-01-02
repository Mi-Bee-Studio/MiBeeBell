package heartbeat

// 覆盖率补齐：runner 生命周期入口、schedule 解析分支、事件标签分支。
// 仅覆盖纯逻辑与可注入时钟的路径，不做真实外呼。

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// WithHook 注册的观察者在超时告警时被回调（SSE 心跳状态面，#125）。
func TestLiftRunnerWithHookFiresDown(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &memBus{}

	mon := mkToken(t, db, "mibee-nvr", 300)
	_, err := db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	w0, err := db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	clock := time.UnixMilli(w0.LastBeatMS + 301_000)

	var calls []string
	runner := NewRunner(db, bus, "node-1", slog.Default()).
		WithClock(func() time.Time { return clock }).
		WithHook(func(source, name, state string) {
			calls = append(calls, source+"/"+name+"/"+state)
		})

	require.NoError(t, runner.ScanOnce(ctx))
	require.Len(t, bus.events, 1, "超时应发布一条事件")
	assert.Equal(t, []string{"mibee-nvr/mibee-nvr/down"}, calls, "hook 应回调一次 down")
}

// Run 在 ctx 取消后返回，不再继续扫描。
func TestLiftRunnerRunStopsOnCancel(t *testing.T) {
	db := openDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := NewRunner(db, &memBus{}, "node-1", slog.Default())
	done := make(chan struct{})
	go func() {
		runner.Run(ctx, 5*time.Millisecond)
		close(done)
	}()
	time.Sleep(120 * time.Millisecond) // 跨过多个 tick，保证 ticker 分支被执行
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未在 ctx 取消后返回")
	}
}

// sourceLabel 优先 token 名，无名 token 回退到 source。
func TestLiftSourceLabelFallback(t *testing.T) {
	assert.Equal(t, "tok", sourceLabel(store.HeartbeatWatch{Name: "tok", Source: "src"}))
	assert.Equal(t, "src", sourceLabel(store.HeartbeatWatch{Source: "src"}), "无名 token 回退到 source")
}

// TimeoutEvent 的可选标签分支：timezone、grace_s、空 schedule 的 interval 回退。
func TestLiftTimeoutEventTags(t *testing.T) {
	w := store.HeartbeatWatch{
		Source: "s1", Name: "看门狗", TimeoutS: 300, LastBeatMS: 1_000_000,
		Timezone: "UTC", GraceS: 60,
	}
	now := time.UnixMilli(1_400_000)
	ev := TimeoutEvent(w, now, "n")
	assert.Equal(t, "UTC", ev.Tags["timezone"])
	assert.Equal(t, "60", ev.Tags["grace_s"])
	assert.Equal(t, "interval:300s", ev.Tags["schedule"], "空 schedule 回退 interval 标签")
	assert.Contains(t, ev.Title, "看门狗")

	w.Schedule = "cron:0 9 * * *"
	ev2 := TimeoutEvent(w, now, "n")
	assert.Equal(t, "cron:0 9 * * *", ev2.Tags["schedule"], "非空 schedule 原样透传")

	w.Timezone = ""
	w.GraceS = 0
	ev3 := TimeoutEvent(w, now, "n")
	assert.NotContains(t, ev3.Tags, "grace_s", "GraceS<=0 不应有 grace_s 标签")
}

// Next 对 interval 与未知 kind 的分支。
func TestLiftScheduleNextIntervalAndUnknown(t *testing.T) {
	s, err := ParseSchedule("interval:5m", "UTC", 0)
	require.NoError(t, err)
	base := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	assert.Equal(t, base.Add(5*time.Minute), s.Next(base))

	unknown := &Schedule{Kind: "weird", Loc: time.UTC}
	assert.True(t, unknown.Next(base).IsZero(), "未知 kind 返回零值")
}

// parseWeekdays：单日、列表、全名区间、非法值。
func TestLiftParseWeekdays(t *testing.T) {
	wd, ok := parseWeekdays("mon,wed,fri")
	require.True(t, ok)
	assert.True(t, wd[1] && wd[3] && wd[5])
	assert.False(t, wd[2])

	wd, ok = parseWeekdays("Monday..Friday")
	require.True(t, ok, "全名区间应可解析")
	for _, d := range []int{1, 2, 3, 4, 5} {
		assert.True(t, wd[d], "周%d 应在区间内", d)
	}
	assert.False(t, wd[0])
	assert.False(t, wd[6])

	wd, ok = parseWeekdays("sunday")
	require.True(t, ok)
	assert.True(t, wd[0])

	wd, ok = parseWeekdays("bad")
	assert.False(t, ok, "非法星期名应失败")
	assert.Nil(t, wd)

	_, ok = parseWeekdays("mon-bad")
	assert.False(t, ok, "区间右端非法应失败")

	wd, ok = parseWeekdays("")
	assert.False(t, ok, "空串应失败")
	assert.Empty(t, wd)
}

// parseCronField 的错误路径与成功值位图。
func TestLiftParseCronFieldErrors(t *testing.T) {
	cases := []struct {
		field string
		min   int
		max   int
		names map[string]int
		errSS string                            // 期望错误子串；空 = 期望成功
		check func(t *testing.T, bits [64]bool) // 成功时的断言
	}{
		{"", 0, 59, nil, "empty", nil},
		{"*/0", 0, 59, nil, "bad step", nil},
		{"*/x", 0, 59, nil, "bad step", nil},
		{"10-5", 0, 59, nil, "reversed", nil},
		{"abc", 0, 59, nil, "bad value", nil},
		{"5", 0, 4, nil, "out of range", nil},
		{"mon-7", 0, 6, dowNames, "reversed", nil},
		{"tue", 0, 6, dowNames, "", func(t *testing.T, bits [64]bool) { assert.True(t, bits[2]) }},
		{"sun", 0, 6, dowNames, "", func(t *testing.T, bits [64]bool) { assert.True(t, bits[0]) }},
		{"may", 1, 12, monthNames, "", func(t *testing.T, bits [64]bool) { assert.True(t, bits[5]) }},
		{"?", 0, 59, nil, "", func(t *testing.T, bits [64]bool) { assert.True(t, bits[15], "? 应全选") }},
		{"1-3/2", 0, 23, nil, "", func(t *testing.T, bits [64]bool) {
			assert.True(t, bits[1] && bits[3])
			assert.False(t, bits[2], "步长 2 不应包含中点")
		}},
	}
	for _, c := range cases {
		bits, err := parseCronField(c.field, c.min, c.max, c.names)
		if c.errSS != "" {
			assert.ErrorContains(t, err, c.errSS, "field=%q", c.field)
			continue
		}
		require.NoError(t, err, "field=%q", c.field)
		if c.check != nil {
			c.check(t, bits)
		}
	}
}

// cron 无可达匹配（2 月 31 日不存在）→ 两年扫描后返回零值。
func TestLiftCronNextImpossibleReturnsZero(t *testing.T) {
	c, err := ParseSchedule("0 0 31 2 *", "UTC", 0)
	require.NoError(t, err)
	assert.True(t, c.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero())
}

// oncalendar 非法日期与非法星期前缀的拒绝分支。
func TestLiftParseOnCalendarBadDateAndPrefix(t *testing.T) {
	_, err := ParseSchedule("oncalendar:Mon 2026 09:00", "", 0)
	assert.Error(t, err, "纯数字日期无连字符应拒绝")

	_, err = ParseSchedule("oncalendar:Zzz *-*-* 09:00", "", 0)
	assert.Error(t, err, "未知星期前缀应拒绝")
}
