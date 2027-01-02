package api

// 覆盖率提升批次 3：抑制规则校验/审计、静音时段、hub 默认容量、
// 登录限流器状态机、ingest token 的 update/delete/reveal 守卫。

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHubDefaultLimit(t *testing.T) {
	assert.Equal(t, 512, NewHub(0).limit, "limit<=0 回落默认 512")
	assert.Equal(t, 512, NewHub(-5).limit)
	assert.Equal(t, 8, NewHub(8).limit)
}

func TestClientKeyBuckets(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{"192.168.1.9:5555", "192.168.1.9"},
		{"", "local"},
		{"@", "local"},
		{"@:gw", "local"},
		{"unix-socket", "unix-socket"}, // 无端口 → 原样
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.RemoteAddr = c.addr
		assert.Equal(t, c.want, clientKey(req), c.addr)
	}
}

func TestLoginLimiterLockoutCycle(t *testing.T) {
	l := newLoginLimiter()
	for i := 0; i < l.maxFails; i++ {
		assert.False(t, l.locked("c1"))
		l.recordFailure("c1")
	}
	assert.True(t, l.locked("c1"), "达到阈值应锁定")

	// 其他 key 不受影响
	assert.False(t, l.locked("c2"))

	// 锁定到期 → 解锁并清零计数
	l.mu.Lock()
	l.lockedUntil["c1"] = time.Now().Add(-time.Second)
	l.mu.Unlock()
	assert.False(t, l.locked("c1"), "过期锁定应解除")
	assert.False(t, l.locked("c1"))

	// 成功登录清零
	l.recordFailure("c3")
	l.recordSuccess("c3")
	l.mu.Lock()
	n := l.fails["c3"]
	l.mu.Unlock()
	assert.Zero(t, n)
}

func TestInhibitionsValidationAndAudit(t *testing.T) {
	_, h, token := newTestAPI(t)

	// 列表（空）
	w, body := get(t, h, token, "/api/v1/inhibitions")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, body, "inhibitions")

	// 审计（空）
	w, body = get(t, h, token, "/api/v1/inhibitions/audit")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, body, "audit")

	// audit 非 GET → 405
	req := httptest.NewRequest(http.MethodPost, "/api/v1/inhibitions/audit", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w2.Code)

	// POST 校验：缺 name
	req = httptest.NewRequest(http.MethodPost, "/api/v1/inhibitions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Contains(t, w3.Body.String(), "name is required")

	// POST 校验：triggers_on 空选择器
	req = httptest.NewRequest(http.MethodPost, "/api/v1/inhibitions", strings.NewReader(
		`{"name":"x","triggers_on":{},"suppress_match":{"source":"nvr"}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	assert.Equal(t, http.StatusBadRequest, w4.Code)
	assert.Contains(t, w4.Body.String(), "triggers_on selector must not be empty")

	// POST 快乐路径
	req = httptest.NewRequest(http.MethodPost, "/api/v1/inhibitions", strings.NewReader(
		`{"name":"maint","triggers_on":{"source":"nvr"},"suppress_match":{"source":"nvr","type":"health.*"}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w5 := httptest.NewRecorder()
	h.ServeHTTP(w5, req)
	require.Less(t, w5.Code, 300, "合法抑制规则应创建成功")

	// 坏 JSON
	req = httptest.NewRequest(http.MethodPost, "/api/v1/inhibitions", strings.NewReader("{bad"))
	req.Header.Set("Authorization", "Bearer "+token)
	w6 := httptest.NewRecorder()
	h.ServeHTTP(w6, req)
	assert.Equal(t, http.StatusBadRequest, w6.Code)
}

func TestMuteIntervalsCrud(t *testing.T) {
	_, h, token := newTestAPI(t)

	// 空列表
	w, body := get(t, h, token, "/api/v1/mute-intervals")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, body, "mute_intervals")

	// POST 校验：缺 name
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mute-intervals", strings.NewReader(
		`{"cron_expr":"0 8 * * *","timezone":"Asia/Shanghai"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusBadRequest, w2.Code)
	assert.Contains(t, w2.Body.String(), "name is required")

	// POST 校验：非法时间窗口（要求 HH:MM-HH:MM）
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mute-intervals", strings.NewReader(
		`{"name":"night","cron_expr":"not-a-window"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusBadRequest, w3.Code)

	// POST 快乐路径（名字带 @ 前缀会被清洗；窗口跨午夜合法）
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mute-intervals", strings.NewReader(
		`{"name":"@night","cron_expr":"23:00-07:00","timezone":"Asia/Shanghai"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	require.Less(t, w4.Code, 300, "合法静音时段应创建成功")

	// 坏 JSON
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mute-intervals", strings.NewReader("{x"))
	req.Header.Set("Authorization", "Bearer "+token)
	w5 := httptest.NewRecorder()
	h.ServeHTTP(w5, req)
	assert.Equal(t, http.StatusBadRequest, w5.Code)
}

func TestIngestTokenGuards(t *testing.T) {
	mux, reg := tokensMux(t)

	// reveal：非数字 id
	w, body := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens/abc/reveal", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, body["error"].(map[string]any)["code"], "bad_id")

	// reveal：不存在的 id
	w, _ = tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens/424242/reveal", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// update：不存在的 id
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/424242",
		`{"name":"renamed"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// update：非数字 id
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/xyz", `{"name":"n"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// update：坏 JSON（先建一个真实 token）
	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens", `{"name":"tok1"}`)
	require.Less(t, w.Code, 300)
	id, _ := created["id"].(float64)
	require.NotZero(t, id)
	idStr := strconv.FormatInt(int64(id), 10)
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/"+idStr, "{bad")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// update 快乐路径：改名（protocols 省略 = 保留）
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/"+idStr,
		`{"name":"tok1-renamed","default_source":"mibee-nvr"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "saved")

	// delete：不存在
	w, _ = tokensRequest(t, mux, http.MethodDelete, "/api/v1/ingest-tokens/424242", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// delete 快乐路径 → registry 热移除
	w, _ = tokensRequest(t, mux, http.MethodDelete, "/api/v1/ingest-tokens/"+idStr, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "deleted")
	assert.Equal(t, 0, reg.Len(), "删除后热注册表应为空")

	// delete：非数字 id
	w, _ = tokensRequest(t, mux, http.MethodDelete, "/api/v1/ingest-tokens/nope", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestIngestTokensNoRegistry(t *testing.T) {
	db, _, _ := newTestAPI(t)
	h := New(Config{DB: db, Hub: NewHub(64)}) // 未接 IngestTokens

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/ingest-tokens"},
		{http.MethodPut, "/api/v1/ingest-tokens/1"},
		{http.MethodDelete, "/api/v1/ingest-tokens/1"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		w := httptest.NewRecorder()
		h.ingestTokens(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code, tc.method)
		assert.Contains(t, w.Body.String(), "no_registry")
	}
}
