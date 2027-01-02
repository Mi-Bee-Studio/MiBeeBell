package qrconnect

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sleepCtx 的四条臂：零时长探活、取消即时假、计时真、取消打断计时。
func TestSleepCtxMatrix(t *testing.T) {
	assert.True(t, sleepCtx(context.Background(), 0), "零时长：ctx 活着即真")
	assert.True(t, sleepCtx(context.Background(), -time.Second), "负时长同零时长")

	cc, cancel := context.WithCancel(context.Background())
	cancel()
	assert.False(t, sleepCtx(cc, 0), "零时长：ctx 已死即假")
	assert.False(t, sleepCtx(cc, time.Hour), "已死的 ctx 不等计时")

	assert.True(t, sleepCtx(context.Background(), 5*time.Millisecond), "计时到点返回真")

	cctx, cancel2 := context.WithCancel(context.Background())
	go func() { time.Sleep(2 * time.Millisecond); cancel2() }()
	assert.False(t, sleepCtx(cctx, time.Hour), "计时被取消打断返回假")
}

// renderQRDataURL：超长内容超出二维码容量时返回渲染错误（Start 前置失败，
// 不会把半截二维码发给前端）。
func TestRenderQRDataURLContentOverflow(t *testing.T) {
	_, err := renderQRDataURL(strings.Repeat("a", 4000))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "render QR")
}

// decryptQQSecret 的边界：坏钥匙编码、钥匙长度不对、坏载荷编码、载荷过短、
// 载荷被篡改（GCM 校验失败）。
func TestDecryptQQSecretEdgeCases(t *testing.T) {
	goodKey := base64.StdEncoding.EncodeToString(make([]byte, 32))

	_, err := decryptQQSecret("abc", "!!!not-base64!!!")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid bind key")

	shortKey := base64.StdEncoding.EncodeToString(make([]byte, 16))
	_, err = decryptQQSecret("abc", shortKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid bind key")

	_, err = decryptQQSecret("!!!not-base64!!!", goodKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid encrypted secret encoding")

	tooShort := base64.StdEncoding.EncodeToString([]byte("short-payload"))
	_, err = decryptQQSecret(tooShort, goodKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too short")

	// 篡改一位密文：GCM 认证失败 → 解密错误（而不是把坏明文交出去）
	sealed := encryptQQForTest(t, goodKey, "the-secret")
	raw, err := base64.StdEncoding.DecodeString(sealed)
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0xff
	_, err = decryptQQSecret(base64.StdEncoding.EncodeToString(raw), goodKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decrypt failed")
}

// qqbot Run 对取消的响应：进循环即退出；轮询中途取消也退出（不吞错误）。
func TestQQRunContextCancellation(t *testing.T) {
	f := &qqQRFlow{m: NewManager(Options{}), taskID: "task-x"}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.Run(cctx, func(Update) {}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled, "循环顶部检查取消")

	// 轮询在途时取消：doJSON 报错且 ctx 已死 → 返回 ctx 错误。
	// 服务端自顾自地在 30ms 后完成响应（不依赖客户端断连触发），避免
	// httptest Close 等待活跃连接的收敛问题。
	block := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(30 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(block.Close)
	f2 := &qqQRFlow{m: NewManager(Options{QQBaseURL: block.URL, QQPollInterval: time.Millisecond}), taskID: "task-y"}
	pctx, pcancel := context.WithCancel(context.Background())
	defer pcancel()
	go func() { time.Sleep(5 * time.Millisecond); pcancel() }()
	_, err = f2.Run(pctx, func(Update) {}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled, "轮询中途取消立即退出")
}

// doJSON 的请求侧错误：payload 编不了 JSON、endpoint 是坏 URL。
func TestManagerDoJSONRequestErrors(t *testing.T) {
	m := NewManager(Options{})
	_, err := m.doJSON(context.Background(), http.MethodGet, "http://ok.test/x",
		map[string]any{"ch": make(chan int)}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal")

	_, err = m.doJSON(context.Background(), http.MethodGet, "http://bad\x00.test/x", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "build request")
}

// scheduleCleanupLocked 重复调度要停掉旧计时器（只保留最后一次）。
func TestScheduleCleanupReplacesTimer(t *testing.T) {
	m := NewManager(Options{SessionTTL: 20 * time.Millisecond})
	s := &session{id: "cleanup-me"}
	m.mu.Lock()
	m.sessions[s.id] = s
	m.scheduleCleanupLocked(s)
	m.scheduleCleanupLocked(s) // 第二次调度停掉第一次的计时器
	m.mu.Unlock()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		_, ok := m.sessions[s.id]
		m.mu.Unlock()
		if !ok {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	m.mu.Lock()
	_, ok := m.sessions[s.id]
	m.mu.Unlock()
	assert.False(t, ok, "TTL 到点后会话被清理")
}

// stubFlow 是 run() 生命周期矩阵的可编程假流。
type stubFlow struct {
	qr  string
	exp time.Time
	fn  func(ctx context.Context, emit func(Update), verify <-chan string) (map[string]string, error)
}

func (f *stubFlow) QR() string {
	if f.qr != "" {
		return f.qr
	}
	return "https://qr.test/connect?task_id=stub"
}

func (f *stubFlow) ExpiresAt() time.Time { return f.exp }

func (f *stubFlow) Run(ctx context.Context, emit func(Update), verify <-chan string) (map[string]string, error) {
	return f.fn(ctx, emit, verify)
}

// runLifecycleHarness 造一个带已注册会话的 manager，直接驱动 run()。
func runLifecycleHarness(t *testing.T, opts Options, save SaveFunc) (*Manager, *session) {
	t.Helper()
	opts.SessionTTL = 5 * time.Second
	m := NewManager(opts)
	if save != nil {
		m.SetSave(save)
	}
	s := &session{id: "sess-lift", typ: typeClawbot, channelID: 7, name: "bell-x", status: StatusWait,
		qrText: "https://qr.test/connect?task_id=stub", qrImage: "data:image/png;base64,AAA",
		verify: make(chan string, 1)}
	m.mu.Lock()
	m.sessions[s.id] = s
	m.mu.Unlock()
	return m, s
}

// run() 生命周期矩阵：确认/保存失败/流错误/流超时/渲染失败/消息更新/保存中取消。
func TestManagerRunFlowLifecycleMatrix(t *testing.T) {
	now := time.Now()

	t.Run("confirm clears qr and exposes channel", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, func(_ context.Context, meta SaveContext, creds map[string]string) (int64, string, error) {
			assert.Equal(t, typeClawbot, meta.Type)
			assert.Equal(t, int64(7), meta.ChannelID)
			assert.Equal(t, "bell-x", meta.Name)
			assert.Equal(t, "creds-1", creds["token"])
			return 42, " Bell-42 ", nil
		})
		f := &stubFlow{exp: now.Add(time.Hour), fn: func(_ context.Context, emit func(Update), _ <-chan string) (map[string]string, error) {
			emit(Update{Status: StatusScaned, Message: "已扫描", ExpiresAt: now.Add(time.Hour)})
			return map[string]string{"token": "creds-1"}, nil
		}}
		m.run(context.Background(), s, f)

		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusConfirmed, snap.Status)
		assert.Equal(t, int64(42), snap.ChannelID, "确认后暴露渠道 id")
		assert.Equal(t, " Bell-42 ", snap.ChannelName)
		assert.Empty(t, snap.QRImage, "凭据形态的二维码在确认后清空")
		assert.Empty(t, snap.QRText)
		assert.EqualValues(t, now.Add(time.Hour).UnixMilli(), snap.ExpiresAt, "流报的过期时间进入快照")
	})

	t.Run("save not configured", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(context.Context, func(Update), <-chan string) (map[string]string, error) {
			return map[string]string{"token": "c"}, nil
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusError, snap.Status)
		assert.Contains(t, snap.Message, "channel storage is not configured")
	})

	t.Run("save failure", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, func(context.Context, SaveContext, map[string]string) (int64, string, error) {
			return 0, "", errors.New("storage broken")
		})
		f := &stubFlow{fn: func(context.Context, func(Update), <-chan string) (map[string]string, error) {
			return map[string]string{"token": "c"}, nil
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusError, snap.Status)
		assert.Contains(t, snap.Message, "storage broken")
	})

	t.Run("flow error", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(context.Context, func(Update), <-chan string) (map[string]string, error) {
			return nil, errors.New("poll exploded")
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusError, snap.Status)
		assert.Contains(t, snap.Message, "poll exploded")
	})

	t.Run("flow timeout becomes expired", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(ctx context.Context, _ func(Update), _ <-chan string) (map[string]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		fctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		m.run(fctx, s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusExpired, snap.Status, "超时是过期而非错误")
		assert.Contains(t, snap.Message, "timed out")
	})

	t.Run("bad qr render fails the session", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(_ context.Context, emit func(Update), _ <-chan string) (map[string]string, error) {
			emit(Update{QRText: "   "}) // 渲染不了的内容
			return nil, errFlowEnded
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusError, snap.Status)
		assert.Contains(t, snap.Message, "failed to render QR code")
	})

	t.Run("message-only update keeps status", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(_ context.Context, emit func(Update), _ <-chan string) (map[string]string, error) {
			emit(Update{Message: "等待扫描"})
			return nil, errFlowEnded
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusWait, snap.Status, "纯消息更新不动状态机")
		assert.Equal(t, "等待扫描", snap.Message)
	})

	t.Run("cancel during save keeps cancelled", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, func(context.Context, SaveContext, map[string]string) (int64, string, error) {
			once.Do(func() { close(started) })
			<-release
			return 9, "bell-9", nil
		})
		f := &stubFlow{fn: func(context.Context, func(Update), <-chan string) (map[string]string, error) {
			return map[string]string{"token": "c"}, nil
		}}
		go func() { m.run(context.Background(), s, f) }()
		<-started
		_, err := m.Cancel(s.id)
		require.NoError(t, err)
		close(release)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			snap, err := m.Get(s.id)
			if err == nil && snap.Status == StatusCancelled {
				assert.Equal(t, StatusCancelled, snap.Status, "保存途中取消：确认结果被丢弃")
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatal("会话未保持取消状态")
	})

	t.Run("emit after cancel is ignored", func(t *testing.T) {
		m, s := runLifecycleHarness(t, Options{FlowTimeout: time.Second}, nil)
		f := &stubFlow{fn: func(_ context.Context, emit func(Update), _ <-chan string) (map[string]string, error) {
			_, _ = m.Cancel(s.id) // 先取消
			emit(Update{Status: StatusScaned, Message: "迟到的扫描"})
			return nil, errFlowEnded
		}}
		m.run(context.Background(), s, f)
		snap, err := m.Get(s.id)
		require.NoError(t, err)
		assert.Equal(t, StatusCancelled, snap.Status, "取消后的流更新被 emit 守卫丢弃")
		assert.Empty(t, snap.Message)
	})
}
