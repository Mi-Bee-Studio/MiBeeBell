package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── wecom_app（企微应用消息：gettoken 缓存 + message/send）──────────

func TestWecomApp(t *testing.T) {
	var tokenCalls, sendCalls int
	var sendToken string
	var sendBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			tokenCalls++
			q := r.URL.Query()
			assert.Equal(t, "CORP", q.Get("corpid"))
			assert.Equal(t, "SEC", q.Get("corpsecret"))
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"T1","expires_in":7200}`))
		case "/cgi-bin/message/send":
			sendCalls++
			sendToken = r.URL.Query().Get("access_token")
			_ = json.NewDecoder(r.Body).Decode(&sendBody)
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		}
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("wecom_app", map[string]string{
		"corpid": "CORP", "secret": "SEC", "agentid": "1000002",
		"to_user": "@all", "api_base": srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.EqualValues(t, 1000002, sendBody["agentid"])
	assert.Equal(t, "@all", sendBody["touser"])
	text := sendBody["text"].(map[string]any)
	assert.Contains(t, text["content"], "cam-1 离线")

	// 第二次发送：token 缓存命中，不再请求 gettoken
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, 1, tokenCalls)
	assert.Equal(t, 2, sendCalls)
	assert.Equal(t, "T1", sendToken)

	burst, window := ch.RateLimit()
	assert.Equal(t, 100, burst)
	assert.Equal(t, time.Minute, window)

	_, err = Build("wecom_app", map[string]string{"corpid": "C", "secret": "S"})
	require.ErrorContains(t, err, `config key "agentid"`)
	_, err = Build("wecom_app", map[string]string{"corpid": "C", "agentid": "1"})
	require.ErrorContains(t, err, `config key "secret"`)
	_, err = Build("wecom_app", map[string]string{"corpid": "C", "secret": "S", "agentid": "abc"})
	require.ErrorContains(t, err, "agentid")
}

func TestWecomAppTokenRefreshOnExpiry(t *testing.T) {
	var tokenCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			tokenCalls++
			tok := "T1"
			if tokenCalls > 1 {
				tok = "T2"
			}
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"` + tok + `","expires_in":7200}`))
		case "/cgi-bin/message/send":
			tok := r.URL.Query().Get("access_token")
			if tok == "T1" {
				// 首个 token 视为已失效（42001）
				_, _ = w.Write([]byte(`{"errcode":42001,"errmsg":"access_token expired"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		}
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("wecom_app", map[string]string{
		"corpid": "C", "secret": "S", "agentid": "1", "api_base": srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()), "42001 后应刷新 token 重试一次成功")
	assert.Equal(t, 2, tokenCalls)
}

// ── twilio（Basic auth + form-encoded）──────────────────────────────

func TestTwilio(t *testing.T) {
	var gotPath, gotAuth, gotCT string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		form = r.PostForm
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"sid":"SM1","status":"queued"}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("twilio", map[string]string{
		"account_sid": "AC1", "auth_token": "TK", "from": "+1500", "to": "+8600", "api_base": srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "/2010-04-01/Accounts/AC1/Messages.json", gotPath)
	assert.Contains(t, gotAuth, "Basic ")
	assert.Contains(t, gotCT, "application/x-www-form-urlencoded")
	assert.Equal(t, "+1500", form.Get("From"))
	assert.Equal(t, "+8600", form.Get("To"))
	assert.Contains(t, form.Get("Body"), "cam-1 离线")

	// 4xx → 错误（Twilio 400 带 code 信封）
	ch2, _ := Build("twilio", map[string]string{
		"account_sid": "AC1", "auth_token": "TK", "from": "+1", "to": "+2", "api_base": fakePlatform(t, 400, `{"code":21211,"message":"invalid To"}`).URL,
	})
	require.ErrorContains(t, ch2.Send(context.Background(), msg()), "http 400")

	burst, _ := ch.RateLimit()
	assert.Equal(t, 30, burst)

	// `to` is recipient-optional since the #72 follow-up: builds empty,
	// Send fails explicitly (audit-visible) instead of the build.
	chNoTo, err := Build("twilio", map[string]string{"account_sid": "AC1", "auth_token": "TK", "from": "+1"})
	require.NoError(t, err)
	require.ErrorContains(t, chNoTo.Send(context.Background(), msg()), `recipient "to"`)
}

// ── pagerduty（Events v2 enqueue）───────────────────────────────────

func TestPagerDuty(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"success","dedup_key":"k1"}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("pagerduty", map[string]string{"routing_key": "RK1", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "RK1", payload["routing_key"]) // Events v2：路由键在请求体
	assert.Equal(t, "trigger", payload["event_action"])
	assert.Equal(t, "k1", payload["dedup_key"])
	pl := payload["payload"].(map[string]any)
	assert.Contains(t, pl["summary"], "cam-1 离线")
	assert.EqualValues(t, "error", pl["severity"]) // severity 直传（PD 四级与 Bell 同名）
	assert.NotEmpty(t, pl["source"])

	// severity 映射：critical/warning/info 原样
	assert.Equal(t, "critical", pdSeverity(bellapi.SeverityCritical))
	assert.Equal(t, "warning", pdSeverity(bellapi.SeverityWarning))
	assert.Equal(t, "info", pdSeverity(bellapi.SeverityInfo))

	ch2, _ := Build("pagerduty", map[string]string{"routing_key": "RK1", "api_base": fakePlatform(t, 400, `{"code":2001,"errors":["bad"]}`).URL})
	require.Error(t, ch2.Send(context.Background(), msg()))

	_, err = Build("pagerduty", nil)
	require.ErrorContains(t, err, `config key "routing_key"`)
}

// ── opsgenie（GenieKey 头）──────────────────────────────────────────

func TestOpsgenie(t *testing.T) {
	var gotAuth string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"result":"Request will be processed","took":1}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("opsgenie", map[string]string{"api_key": "GK1", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "GenieKey GK1", gotAuth)
	assert.Contains(t, payload["message"], "cam-1 离线")
	assert.Contains(t, payload["description"], "NVR-01")
	assert.Equal(t, "P2", payload["priority"]) // error → P2

	// severity → P1..P4
	assert.Equal(t, "P1", ogPriority(bellapi.SeverityCritical))
	assert.Equal(t, "P2", ogPriority(bellapi.SeverityError))
	assert.Equal(t, "P3", ogPriority(bellapi.SeverityWarning))
	assert.Equal(t, "P4", ogPriority(bellapi.SeverityInfo))

	_, err = Build("opsgenie", nil)
	require.ErrorContains(t, err, `config key "api_key"`)
}

// ── LINE Messaging API push ─────────────────────────────────────────

func TestLINE(t *testing.T) {
	var gotAuth string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&payload)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("line", map[string]string{"token": "LT", "to": "U123", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "Bearer LT", gotAuth)
	assert.Equal(t, "U123", payload["to"])
	msgs := payload["messages"].([]any)
	first := msgs[0].(map[string]any)
	assert.Equal(t, "text", first["type"])
	assert.Contains(t, first["text"], "cam-1 离线")

	ch2, _ := Build("line", map[string]string{"token": "LT", "to": "U1", "api_base": fakePlatform(t, 401, `{"message":"Invalid channel access token"}`).URL})
	require.Error(t, ch2.Send(context.Background(), msg()))

	// `to` is recipient-optional since the #72 follow-up: builds empty,
	// Send fails explicitly (audit-visible) instead of the build.
	chNoTo, err := Build("line", map[string]string{"token": "LT"})
	require.NoError(t, err)
	require.ErrorContains(t, chNoTo.Send(context.Background(), msg()), `recipient "to"`)
}
