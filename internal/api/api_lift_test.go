package api

// 覆盖率提升批次（v0.3.2）：聚焦 api.go 主文件的错误分支与 setup 状态机、
// 渠道测试端点、silence 删除路径与 AI 状态面。断言一律验证状态码 + 信封语义。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

func TestPathID(t *testing.T) {
	id, rest := pathID("/12/rest")
	assert.Equal(t, int64(12), id)
	assert.Equal(t, "rest", rest)

	id, rest = pathID("/")
	assert.Zero(t, id)
	assert.Empty(t, rest)

	id, rest = pathID("abc")
	assert.Zero(t, id, "非数字 id 解析为 0")
	assert.Empty(t, rest)

	id, rest = pathID("/7")
	assert.Equal(t, int64(7), id)
	assert.Empty(t, rest)
}

func TestParseMSTable(t *testing.T) {
	assert.Zero(t, parseMS(""))
	assert.Zero(t, parseMS("abc"))
	assert.Equal(t, int64(123), parseMS("123"))
}

// muxOf 把 Handler 注册到裸 mux（未配 auth 的 handler 走直接调用或本 helper）。
func muxOf(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

func TestStatusAndWrite(t *testing.T) {
	w := httptest.NewRecorder()
	statusAndWrite(w, sql.ErrNoRows)
	assert.Equal(t, http.StatusNotFound, w.Code, "ErrNoRows → 404")

	w = httptest.NewRecorder()
	statusAndWrite(w, errors.New("boom"))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestLoginBadJSON(t *testing.T) {
	_, h, _ := newTestAPI(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{invalid"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, "坏 JSON → bad_json 信封")
	assert.Contains(t, w.Body.String(), "bad_json")
}

func TestStreamTokenIssued(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, body := get(t, h, token, "/api/v1/auth/stream-token")
	require.Equal(t, http.StatusOK, w.Code)
	st, _ := body["stream_token"].(string)
	require.NotEmpty(t, st, "应签发 stream_token")

	// 签发的 stream token 必须能过 /api/stream 的校验门（带超时防 SSE 挂住）
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/stream?token="+st, nil).WithContext(ctx)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.NotEqual(t, http.StatusUnauthorized, w2.Code, "合法 stream_token 不应 401")
}

// ── setup 状态机 ─────────────────────────────────────────────────────────

func TestSetupStatusStates(t *testing.T) {
	// 已配置密码的常规实例
	_, h, _ := newTestAPI(t)
	w, body := get(t, h, "", "/api/v1/auth/setup-status")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, body["needs_setup"], "已配置密码 → needs_setup=false")

	// 未配置密码（全新安装）
	fresh := muxOf(New(Config{Hub: NewHub(64)}))
	w2, body2 := get(t, fresh, "", "/api/v1/auth/setup-status")
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, true, body2["needs_setup"])

	// 非 GET 拒绝
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup-status", nil)
	w3 := httptest.NewRecorder()
	fresh.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w3.Code)
}

func TestSetupPasswordGuardRails(t *testing.T) {
	// 已配置实例 → already_configured
	_, h, _ := newTestAPI(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"longenough1"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "already_configured")

	// GET → 405
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/setup", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 全新实例但 config/auth 未接线 → no_config
	bare := muxOf(New(Config{Hub: NewHub(64)}))
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"longenough1"}`))
	w = httptest.NewRecorder()
	bare.ServeHTTP(w, req)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "no_config")

	// 接线齐全：坏 JSON / 过短密码 / 成功签发
	hash, err := config.HashPassword("seedpw123")
	require.NoError(t, err)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	wired := muxOf(New(Config{
		Hub: NewHub(64), Auth: auth.New(hash, "test"),
		BaseCfg: &config.Config{}, CfgPath: cfgPath,
	}))

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader("{bad"))
	w = httptest.NewRecorder()
	wired.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"short"}`))
	w = httptest.NewRecorder()
	wired.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "too_short")

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"longenough1"}`))
	w = httptest.NewRecorder()
	wired.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "首跑设置密码应成功并签发双 token")
	var resp struct {
		Token       string `json:"token"`
		StreamToken string `json:"stream_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.Token)
	assert.NotEmpty(t, resp.StreamToken)

	// 重复设置再次拒绝
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"longenough2"}`))
	w = httptest.NewRecorder()
	wired.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── deliveries/stats 参数语义 ────────────────────────────────────────────

func TestDeliveryStatsParams(t *testing.T) {
	_, h, token := newTestAPI(t)

	w, body := get(t, h, token, "/api/v1/deliveries/stats")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, body, "stats")

	// 非法 hours → 默认 24；超上限 → 钳到 720（30 天）
	for _, q := range []string{"?hours=abc", "?hours=-5", "?hours=999999"} {
		w, _ = get(t, h, token, "/api/v1/deliveries/stats"+q)
		assert.Equal(t, http.StatusOK, w.Code, q)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/deliveries/stats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w2.Code)
}

func TestRulesBadJSON(t *testing.T) {
	_, h, token := newTestAPI(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rules", strings.NewReader("{nope"))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── channels 写入校验与连通性测试端点 ────────────────────────────────────

func TestChannelsWriteGuards(t *testing.T) {
	_, h, token := newTestAPI(t)

	// PUT → 405
	req := httptest.NewRequest(http.MethodPut, "/api/v1/channels", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 坏 JSON
	req = httptest.NewRequest(http.MethodPost, "/api/v1/channels", strings.NewReader("{bad"))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 缺 name/type
	req = httptest.NewRequest(http.MethodPost, "/api/v1/channels", strings.NewReader(`{"name":"only-name"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "missing")
}

// createChannelRow 直插一个渠道行（绕过 validateChannelMode 的 webhook 依赖）。
func createChannelRow(t *testing.T, db *store.DB, name, typ, mode, cfgJSON string) {
	t.Helper()
	c := &store.Channel{Name: name, Type: typ, Enabled: true, Mode: mode, ConfigJSON: cfgJSON}
	require.NoError(t, db.InsertChannel(context.Background(), c))
}

func TestChannelTestEndpoint(t *testing.T) {
	db, h, token := newTestAPI(t)

	// 404：渠道不存在
	w, _ := get(t, h, token, "/api/v1/channels/ghost/test")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "not_found")

	// 400：模板渠道不能直接测试
	createChannelRow(t, db, "tmpl", "gotify", store.ChannelModeTemplate, `{}`)
	w, _ = get(t, h, token, "/api/v1/channels/tmpl/test")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "template_channel")

	// 400：未知类型构建失败
	createChannelRow(t, db, "badtype", "no_such_type", store.ChannelModeBroadcast, `{}`)
	w, _ = get(t, h, token, "/api/v1/channels/badtype/test")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "build")

	// 502：gotify 目标返回 500
	fail := httptest.NewServer(stubStatus(500))
	t.Cleanup(fail.Close)
	createChannelRow(t, db, "gotfail", "gotify", store.ChannelModeBroadcast,
		`{"server":"`+fail.URL+`","token":"tkn"}`)
	w, _ = get(t, h, token, "/api/v1/channels/gotfail/test")
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "send")

	// 200：gotify 目标返回 200
	ok := httptest.NewServer(stubStatus(200))
	t.Cleanup(ok.Close)
	createChannelRow(t, db, "gotok", "gotify", store.ChannelModeBroadcast,
		`{"server":"`+ok.URL+`","token":"tkn"}`)
	w, _ = get(t, h, token, "/api/v1/channels/gotok/test")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"sent"`)
}

// stubStatus 固定状态码的 httptest 后端。
func stubStatus(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

// ── silences 删除路径 ────────────────────────────────────────────────────

func TestSilencesByIDGuards(t *testing.T) {
	db, h, token := newTestAPI(t)

	// 非 DELETE
	req := httptest.NewRequest(http.MethodGet, "/api/v1/silences/5", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 非数字 / 0 id
	for _, p := range []string{"/api/v1/silences/abc", "/api/v1/silences/0"} {
		req = httptest.NewRequest(http.MethodDelete, p, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, p)
		assert.Contains(t, w.Body.String(), "bad_id")
	}

	// 快乐路径：插入 → 删除，onSilenceChange 钩子应收到 delete。
	// h2 未配 auth，直接调用 silencesByID（绕过 authed 包装，钩子语义不变）。
	var hookOp string
	var hookSil store.Silence
	h2 := New(Config{DB: db, Hub: NewHub(64),
		OnSilenceChange: func(op string, s store.Silence) { hookOp, hookSil = op, s }})
	sil := &store.Silence{Match: rule.Match{}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: "lift", CreatedBy: "t"}
	require.NoError(t, db.InsertSilence(context.Background(), sil))
	deleted := h2.findSilence(sil.ID)
	require.NotNil(t, deleted)
	assert.Nil(t, h2.findSilence(424242), "未命中 id → nil")

	rec := httptest.NewRecorder()
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/v1/silences/"+strconv.FormatInt(sil.ID, 10), nil)
	h2.silencesByID(rec, reqDel)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "deleted")
	assert.Equal(t, "delete", hookOp)
	assert.Equal(t, sil.ID, hookSil.ID)
}

// ── AI / mesh 状态面 ─────────────────────────────────────────────────────

func TestAIStatusSurface(t *testing.T) {
	// aiStatusFn 未挂载 → 空分析器列表
	bare := New(Config{Hub: NewHub(64)})
	w := httptest.NewRecorder()
	bare.aiStatus(w, httptest.NewRequest(http.MethodGet, "/api/v1/ai/status", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var snap pipeline.AIStatusSnapshot
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &snap))
	assert.Empty(t, snap.Analyzers)

	// 非 GET 拒绝
	w = httptest.NewRecorder()
	bare.aiStatus(w, httptest.NewRequest(http.MethodPost, "/api/v1/ai/status", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 挂载快照源 → 原样透传
	mounted := New(Config{Hub: NewHub(64), AIStatus: func() pipeline.AIStatusSnapshot {
		return pipeline.AIStatusSnapshot{Analyzers: []pipeline.AnalyzerStatus{{Name: "triage"}}}
	}})
	w = httptest.NewRecorder()
	mounted.aiStatus(w, httptest.NewRequest(http.MethodGet, "/api/v1/ai/status", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &snap))
	require.Len(t, snap.Analyzers, 1)
	assert.Equal(t, "triage", snap.Analyzers[0].Name)
}

func TestMeshStatusDisabled(t *testing.T) {
	bare := New(Config{Hub: NewHub(64)})
	w := httptest.NewRecorder()
	bare.meshStatus(w, httptest.NewRequest(http.MethodGet, "/api/v1/mesh", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "false")
}
