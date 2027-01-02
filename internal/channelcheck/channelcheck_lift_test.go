package channelcheck

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NewRunner 的零超时兜底为 10s（settings 保存前的初始形态）。
func TestNewRunnerDefaultTimeout(t *testing.T) {
	db := openDB(t)
	r := NewRunner(db, &memBus{}, "n", slog.Default(), 0)
	assert.Equal(t, 10*time.Second, r.timeout, "timeout<=0 兜底 10s")
}

// SetTimeout 热更新：正数生效，非正数忽略（保持现值）。
func TestSetTimeoutHotUpdate(t *testing.T) {
	db := openDB(t)
	r := NewRunner(db, &memBus{}, "n", slog.Default(), time.Second)
	r.SetTimeout(50 * time.Millisecond)
	assert.Equal(t, 50*time.Millisecond, r.timeout)
	r.SetTimeout(0)
	assert.Equal(t, 50*time.Millisecond, r.timeout, "非正数不生效")
	r.SetTimeout(-1)
	assert.Equal(t, 50*time.Millisecond, r.timeout)
}

// Probe：渠道类型构建失败时报 "build:" 错误（配置错误要在巡检里现形）。
func TestProbeBuildFailure(t *testing.T) {
	ok, errMsg, _ := Probe(context.Background(), store.Channel{
		Name: "ghost-type", Type: "no-such-channel-type", Enabled: true, ConfigJSON: `{}`})
	assert.False(t, ok)
	assert.Contains(t, errMsg, "build:")
}

// syncBus 在 memBus 外加锁：Run 的 goroutine 并发 Publish，主测试
// goroutine 轮询读取，-race 下必须互斥。
type syncBus struct {
	mu     sync.Mutex
	events []*bellapi.Event
}

func (b *syncBus) Publish(ev *bellapi.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, ev)
}

func (b *syncBus) snapshot() []*bellapi.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*bellapi.Event(nil), b.events...)
}

// Run 周期循环：tick 触发 CheckOnce（故障渠道在 bus 上现形），ctx 取消即停。
// 健康渠道按设计不打扰任何人（翻转检测），所以这里挂一个死端点。
func TestRunProbesEachTickAndStops(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &syncBus{}
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	deadURL := dead.URL
	dead.Close() // 不可达：探测必失败
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "run-probe", Type: "webhook", Enabled: true,
		ConfigJSON: `{"url":"` + deadURL + `"}`}))

	r := NewRunner(db, bus, "node-1", slog.Default(), 2*time.Second)
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(cctx, 5*time.Millisecond); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for len(bus.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on ctx cancellation")
	}
	events := bus.snapshot()
	require.NotEmpty(t, events, "tick 触发了一次巡检")
	assert.Equal(t, "channel.unhealthy", events[0].Type)

	// 健康状态已随巡检落库
	got, err := db.GetChannel(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, "degraded", got.HealthStatus)
}

// Run 里 sweep 出错（库已关）只记日志继续循环，ctx 取消后干净退出。
func TestRunSurvivesSweepErrorOnClosedDB(t *testing.T) {
	db := openDB(t)
	r := NewRunner(db, &memBus{}, "n", slog.Default(), time.Second)
	require.NoError(t, db.Close()) // ListChannels 报错 → sweep 失败路径

	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(cctx, 5*time.Millisecond); close(done) }()
	time.Sleep(40 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on ctx cancellation")
	}
}

// CheckOnce 直接对关闭的库上抛错误（Run 里才是记日志降级）。
func TestCheckOnceClosedDBReturnsError(t *testing.T) {
	db := openDB(t)
	r := NewRunner(db, &memBus{}, "n", slog.Default(), time.Second)
	require.NoError(t, db.Close())
	assert.Error(t, r.CheckOnce(context.Background()))
}
