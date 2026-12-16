package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sevMsg(sev string) bellapi.RenderedMessage {
	m := msg()
	m.Severity = sev
	return m
}

// ── Bark（iOS 推送，可自建 server）────────────────────────────────────

func TestBarkChannel(t *testing.T) {
	var gotPath string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("bark", map[string]string{"key": "K1", "server": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "/push", gotPath)
	assert.Equal(t, "K1", payload["device_key"])
	assert.Equal(t, "【错误】cam-1 离线", payload["title"])
	assert.Contains(t, payload["body"], "NVR-01")
	assert.Equal(t, "MiBeeBell", payload["group"])

	// Bark 成功响应 code==200 —— 通用信封把非零 code 视为错误，bark 必须自判
	// code!=200 → 错误
	ch2, err := Build("bark", map[string]string{"key": "K1", "server": fakePlatform(t, 200, `{"code":400,"message":"bad key"}`).URL})
	require.NoError(t, err)
	require.ErrorContains(t, ch2.Send(context.Background(), msg()), "bark")

	// HTTP 4xx → 错误
	ch3, _ := Build("bark", map[string]string{"key": "K1", "server": fakePlatform(t, 400, `{"code":400}`).URL})
	require.Error(t, ch3.Send(context.Background(), msg()))

	// critical → timeSensitive 级别（穿透专注模式）
	var payload2 map[string]any
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload2)
		_, _ = w.Write([]byte(`{"code":200}`))
	}))
	t.Cleanup(srv2.Close)
	ch4, _ := Build("bark", map[string]string{"key": "K1", "server": srv2.URL})
	require.NoError(t, ch4.Send(context.Background(), sevMsg(bellapi.SeverityCritical)))
	assert.Equal(t, "timeSensitive", payload2["level"])

	burst, window := ch.RateLimit()
	assert.Equal(t, 20, burst)
	assert.Equal(t, time.Minute, window)

	// `key` is recipient-optional since the #72 follow-up: builds empty,
	// Send fails explicitly (audit-visible) instead of the build.
	chEmpty, err := Build("bark", nil)
	require.NoError(t, err)
	require.ErrorContains(t, chEmpty.Send(context.Background(), msg()), `recipient "key"`)
}

// ── ntfy（自建或 ntfy.sh）────────────────────────────────────────────

func TestNtfyChannel(t *testing.T) {
	var gotPath, gotAuth string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m1","time":1,"event":"message","topic":"home-alert"}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("ntfy", map[string]string{"topic": "home-alert", "server": srv.URL, "token": "tk_1"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "/", gotPath) // JSON 发布打到根路径
	assert.Equal(t, "Bearer tk_1", gotAuth)
	assert.Equal(t, "home-alert", payload["topic"])
	assert.Equal(t, "【错误】cam-1 离线", payload["title"])
	assert.Contains(t, payload["message"], "NVR-01")
	assert.EqualValues(t, 4, payload["priority"]) // error → high

	// severity → priority 映射：info/warning→3（default），critical→5（urgent）
	assert.EqualValues(t, 3, ntfyPriority(bellapi.SeverityInfo))
	assert.EqualValues(t, 3, ntfyPriority(bellapi.SeverityWarning))
	assert.EqualValues(t, 4, ntfyPriority(bellapi.SeverityError))
	assert.EqualValues(t, 5, ntfyPriority(bellapi.SeverityCritical))

	// 4xx → 错误（ntfy 错误信封带 http 字段，HTTP 状态先拦）
	ch2, _ := Build("ntfy", map[string]string{"topic": "t", "server": fakePlatform(t, 409, `{"code":40901,"http":409,"error":"..."}`).URL})
	require.Error(t, ch2.Send(context.Background(), msg()))

	burst, window := ch.RateLimit()
	assert.Equal(t, 12, burst)
	assert.Equal(t, time.Minute, window)

	// `topic` is recipient-optional since the #72 follow-up: builds empty,
	// Send fails explicitly (audit-visible) instead of the build.
	chNoTopic, err := Build("ntfy", nil)
	require.NoError(t, err)
	require.ErrorContains(t, chNoTopic.Send(context.Background(), msg()), `recipient "topic"`)
}

// ── Pushover ─────────────────────────────────────────────────────────

func TestPushoverChannel(t *testing.T) {
	var gotPath, gotCT string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":1,"request":"r1"}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("pushover", map[string]string{"token": "T1", "user": "U1", "api_base": srv.URL + "/1/messages.json"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "/1/messages.json", gotPath)
	assert.Contains(t, gotCT, "application/x-www-form-urlencoded")
	assert.Equal(t, "T1", form.Get("token"))
	assert.Equal(t, "U1", form.Get("user"))
	assert.Equal(t, "【错误】cam-1 离线", form.Get("title"))
	assert.Equal(t, "1", form.Get("priority")) // error → high

	// title 50 字符截断
	long := msg()
	long.Title = strings.Repeat("标", 60)
	chL, _ := Build("pushover", map[string]string{"token": "T", "user": "U", "api_base": srv.URL + "/1/messages.json"})
	require.NoError(t, chL.Send(context.Background(), long))
	assert.LessOrEqual(t, len([]rune(form.Get("title"))), 50)

	// critical → emergency（必须带 retry/expire）
	chC, _ := Build("pushover", map[string]string{"token": "T", "user": "U", "api_base": srv.URL + "/1/messages.json"})
	require.NoError(t, chC.Send(context.Background(), sevMsg(bellapi.SeverityCritical)))
	assert.Equal(t, "2", form.Get("priority"))
	assert.Equal(t, "60", form.Get("retry"))
	assert.Equal(t, "3600", form.Get("expire"))

	// severity → priority：info→-1（静默），warning→0
	assert.Equal(t, -1, pushoverPriority(bellapi.SeverityInfo))
	assert.Equal(t, 0, pushoverPriority(bellapi.SeverityWarning))

	// status:0（HTTP 200 下）→ pushover 信封错误
	ch2, _ := Build("pushover", map[string]string{"token": "T", "user": "U", "api_base": fakePlatform(t, 200, `{"status":0,"errors":["user invalid"]}`).URL})
	require.ErrorContains(t, ch2.Send(context.Background(), msg()), "pushover")

	// HTTP 4xx → http 状态错误（dispatch 按 "http NNN" 分类重试）
	ch3, _ := Build("pushover", map[string]string{"token": "T", "user": "U", "api_base": fakePlatform(t, 400, `{"status":0}`).URL})
	require.ErrorContains(t, ch3.Send(context.Background(), msg()), "http 400")

	burst, window := ch.RateLimit()
	assert.Equal(t, 60, burst)
	assert.Equal(t, time.Minute, window)

	// `user` is recipient-optional since the #72 follow-up: builds empty,
	// Send fails explicitly (audit-visible) instead of the build.
	chNoUser, err := Build("pushover", map[string]string{"token": "T"})
	require.NoError(t, err)
	require.ErrorContains(t, chNoUser.Send(context.Background(), msg()), `recipient "user"`)
}
