package federation

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Sites 返回配置的站点注册表（原样 name+url）；WithResultHook 注册的观察者
// 必须在每次 push 结果落账时收到同一份结论（ok 与失败各一次）。
func TestPusherSitesRegistryAndResultHook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError) // 拒收：非 2xx 分支
	}))
	t.Cleanup(srv.Close)

	hookCalls := struct {
		mu    sync.Mutex
		sites []string
		ops   []string
		oks   []bool
		errs  []string
	}{}
	p := NewPusher("center", []config.FederationSite{
		{Name: "rejecting", URL: srv.URL, Token: "t", AllowInsecure: true},
	}, slog.Default()).
		WithResultHook(func(site, op string, ok bool, errMsg string) {
			hookCalls.mu.Lock()
			defer hookCalls.mu.Unlock()
			hookCalls.sites = append(hookCalls.sites, site)
			hookCalls.ops = append(hookCalls.ops, op)
			hookCalls.oks = append(hookCalls.oks, ok)
			hookCalls.errs = append(hookCalls.errs, errMsg)
		})

	sites := p.Sites()
	require.Len(t, sites, 1)
	assert.Equal(t, "rejecting", sites[0].Name)
	assert.Equal(t, srv.URL, sites[0].URL)

	p.PushSilence("upsert", WireSilence{ID: 1})
	deadline := time.Now().Add(2 * time.Second)
	// 等待轮询也必须持锁读：结果钩子在 deliver goroutine 里并发追加
	for func() int {
		hookCalls.mu.Lock()
		defer hookCalls.mu.Unlock()
		return len(hookCalls.sites)
	}() < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	hookCalls.mu.Lock()
	defer hookCalls.mu.Unlock()
	require.Len(t, hookCalls.sites, 1, "结果钩子收到一次回执")
	assert.Equal(t, "rejecting", hookCalls.sites[0])
	assert.Equal(t, "upsert", hookCalls.ops[0])
	assert.False(t, hookCalls.oks[0], "HTTP 500 记为失败")
	assert.Contains(t, hookCalls.errs[0], "HTTP 500")

	st := p.Statuses()
	require.Len(t, st, 1)
	assert.False(t, st[0].LastOK)
	assert.Contains(t, st[0].Error, "HTTP 500")
}

// 请求构造失败（非法 URL）必须按失败落账，而不是 panic 或静默丢弃。
func TestPusherDeliverRequestBuildFailure(t *testing.T) {
	p := NewPusher("center", []config.FederationSite{
		{Name: "bad-url", URL: "http://bad\x7f host", Token: "t"}, // 控制字符：NewRequest 报错
	}, slog.Default())
	p.PushSilence("delete", WireSilence{ID: 9})

	deadline := time.Now().Add(2 * time.Second)
	for {
		st := p.Statuses()
		if (len(st) == 1 && st[0].HasPush) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := p.Statuses()
	require.Len(t, st, 1)
	assert.False(t, st[0].LastOK)
	assert.True(t, st[0].HasPush)
	assert.NotEmpty(t, st[0].Error)
	assert.True(t, strings.Contains(st[0].Error, "invalid control character") ||
		strings.Contains(st[0].Error, "parse"), "错误应来自 URL 解析: %s", st[0].Error)
}

// 空站点表：PushSilence 是 no-op，不产生任何状态与 panic。
func TestPusherSilenceWithNoSites(t *testing.T) {
	p := NewPusher("center", nil, slog.Default())
	p.PushSilence("upsert", WireSilence{ID: 2})
	assert.Empty(t, p.Statuses())
	assert.Empty(t, p.Sites())
}
