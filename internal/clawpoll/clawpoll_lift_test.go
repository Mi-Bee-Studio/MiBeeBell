package clawpoll

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Run 的 every<=0 兜底（取 15s 默认档），ctx 取消即返回。
func TestRunDefaultIntervalWhenZero(t *testing.T) {
	db := openDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { NewRunner(db, nil).Run(ctx, 0); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run(every=0) 未随 ctx 取消返回")
	}
}

// Run 里 sweep 失败（库已关）只记日志继续循环，取消后干净退出。
func TestRunSurvivesSweepErrorOnClosedDB(t *testing.T) {
	db := openDB(t)
	require.NoError(t, db.Close()) // ListChannels 报错 → sweep 失败路径
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { NewRunner(db, nil).Run(cctx, 3*time.Millisecond); close(done) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on ctx cancellation")
	}
}

// SweepOnce 对关闭的库上抛错误（Run 里才是记日志降级）。
func TestSweepOnceClosedDBReturnsError(t *testing.T) {
	db := openDB(t)
	r := NewRunner(db, slog.Default())
	require.NoError(t, db.Close())
	assert.Error(t, r.SweepOnce(context.Background()))
}

// 配置不是合法 JSON 的 clawbot 行：记日志跳过，绝不炸 sweep。
func TestSweepOnceSkipsUnparsableConfig(t *testing.T) {
	db := openDB(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "broken-json", Type: "clawbot", Enabled: true, ConfigJSON: `not-json`}))
	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(context.Background()))
}

// getupdates 的普通业务错误（-2 节流、HTTP 500、坏 JSON）都走「记日志跳过」，
// 不中断对其他渠道的轮询，也不算 -14 暂停。
func TestSweepOnceToleratesPollErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp string
		code int
	}{
		{"throttle", `{"ret":-2,"errmsg":"prepare failed"}`, 200},
		{"http500", "server exploded", 500},
		{"badjson", `{"ret":`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			var polls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				polls.Add(1)
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.resp))
			}))
			t.Cleanup(srv.Close)
			ctx := context.Background()
			require.NoError(t, db.InsertChannel(ctx, &store.Channel{
				Name: "claw-" + tc.name, Type: "clawbot", Enabled: true,
				ConfigJSON: `{"bot_token":"tb","api_base":"` + srv.URL + `","ilink_bot_id":"BOT-E"}`,
			}))
			r := NewRunner(db, slog.Default()).WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) })

			require.NoError(t, r.SweepOnce(ctx), "单渠道轮询失败不炸 sweep")
			assert.Equal(t, int64(1), polls.Load(), "未进入 -14 暂停：只轮询这一次")

			cur, err := db.GetClawCursor(ctx, "BOT-E")
			require.NoError(t, err)
			assert.Empty(t, cur, "失败的轮询不推进游标")
		})
	}
}

// 响应不带 get_updates_buf 时不覆盖既有游标；入站事件按提示配额落会话。
func TestSweepOnceKeepsCursorWhenBufEmpty(t *testing.T) {
	db := openDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/getupdates" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"get_updates_buf":"","msgs":[]}`))
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "claw-quiet", Type: "clawbot", Enabled: true,
		ConfigJSON: `{"bot_token":"tb","api_base":"` + srv.URL + `","ilink_bot_id":"BOT-Q"}`,
	}))
	require.NoError(t, db.SetClawCursor(ctx, "BOT-Q", "keep-1"))

	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(ctx))
	cur, err := db.GetClawCursor(ctx, "BOT-Q")
	require.NoError(t, err)
	assert.Equal(t, "keep-1", cur, "空 buf 不清掉已持久化的游标")
}
