package hook

// 覆盖率补齐：限流拒绝、body 读取失败、Bark 路径空段、header 模式协议门/
// 空载荷、各协议解析错误分支、DingTalk 签名后解码失败、topic 查询参数回退。
// 注：webhook.DecodeEnvelope 全部错误均为 StatusError，post 里兜底的
// 纯 error 分支（bad_json 400）为防御性死代码，单测不可达，见任务报告。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/protocol"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 冻结时钟 + 连环请求 → 每令牌突发额度耗尽后 429（Retry-After: 1）。
func TestLiftHookRateLimited(t *testing.T) {
	h, _ := newHook(t)
	now := time.Unix(1_900_000_000, 0)
	h.now = func() time.Time { return now } // 不流动 → 额度只减不补

	limited := false
	for i := 0; i < 200; i++ {
		w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"nothing":"matches"}`)
		if w.Code == http.StatusTooManyRequests {
			limited = true
			assert.Equal(t, "1", w.Header().Get("Retry-After"), "429 应带 Retry-After: 1")
			break
		}
	}
	assert.True(t, limited, "突发 120 后应限流")
}

type liftErrBody struct{}

func (liftErrBody) Read([]byte) (int, error) { return 0, errors.New("read boom") }

// 请求体读取失败 → 400 read_body。
func TestLiftHookBodyReadError(t *testing.T) {
	h, _ := newHook(t)
	req := httptest.NewRequest(http.MethodPost, "/hook/tok-all", liftErrBody{})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "read_body")
}

// Bark 路径形态不带任何段 → 400 missing_fields。
func TestLiftBarkPathNoSegments(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodGet, "/hook/tok-all", "")
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "missing_fields")
	assert.Nil(t, rec.last(), "未发布事件")
}

// header 模式但 token 未启用 simple 协议 → 403。
func TestLiftHeaderModeProtocolDisabled(t *testing.T) {
	h, rec := newHook(t)
	req := httptest.NewRequest(http.MethodPost, "/hook/tok-web", strings.NewReader("body"))
	req.Header.Set("X-Tags", "ci")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "protocol_disabled")
	assert.Nil(t, rec.last())
}

// header 模式但 title+message 全空 → 400 missing_fields。
func TestLiftHeaderModeEmptyPayload(t *testing.T) {
	h, rec := newHook(t)
	req := httptest.NewRequest(http.MethodPost, "/hook/tok-all", strings.NewReader(""))
	req.Header.Set("X-Priority", "1") // 足以触发 header 模式
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "missing_fields")
	assert.Nil(t, rec.last())
}

// 各协议被检测命中后自身解析失败的 400 分支。
func TestLiftProtocolParseErrors(t *testing.T) {
	h, rec := newHook(t)
	cases := []struct {
		name    string
		payload string
		wantSS  string
	}{
		{"pagerduty", `{"routing_key":"rk"}`, "bad_payload"},
		{"alertmanager", `{"alerts":42}`, "not an Alertmanager webhook payload"},
		{"grafana", `{"ruleId":7,"alerts":"x"}`, "not a Grafana webhook payload"},
		{"simple", `{"topic":"t"}`, "not a simple-JSON payload"},
		{"bark-json", `{"device_key":"tok-all"}`, "missing_fields"},
	}
	for _, c := range cases {
		w := hookReq(h, http.MethodPost, "/hook/tok-all", c.payload)
		require.Equal(t, http.StatusBadRequest, w.Code, c.name)
		assert.Contains(t, w.Body.String(), c.wantSS, c.name)
	}
	assert.Nil(t, rec.last(), "全部失败，无事件发布")
}

// DingTalk：签名通过但载荷解码失败 → payloadErr 走 dingtalk 信封。
func TestLiftDingTalkDecodeErrorAfterSign(t *testing.T) {
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-ding-empty", webhook.Entry{
		Source: "dg", Protocols: []string{protocol.DingTalk}, BotSecret: "sec-ding",
	})
	rec := &recorder{}
	h := New(reg, rec, "n")

	ts := time.Now().UnixMilli()
	q := url.Values{}
	q.Set("timestamp", itoa(ts))
	q.Set("sign", signDingTalk("sec-ding", itoa(ts)))
	w := hookReq(h, http.MethodPost, "/hook/tok-ding-empty?"+q.Encode(),
		`{"msgtype":"text","text":{"content":""}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 400010, bodyMap(t, w)["errcode"], "空内容走 dingtalk 信封")
	assert.Nil(t, rec.last())
}

// ntfy header 模式：无 X-Topic 时回退 ?topic= 查询参数（firstNonEmpty b 支）。
func TestLiftHeaderModeTopicQueryFallback(t *testing.T) {
	h, rec := newHook(t)
	req := httptest.NewRequest(http.MethodPost, "/hook/tok-all?topic=from-query", strings.NewReader("hello"))
	req.Header.Set("X-Title", "t")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "from-query", ev.SourceRef, "X-Topic 缺省回退查询参数")
}
