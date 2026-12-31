package channel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msg() bellapi.RenderedMessage {
	return bellapi.RenderedMessage{
		Title: "【错误】cam-1 离线", Body: "NVR-01 失联", Severity: bellapi.SeverityError, Lang: "zh-CN",
		EventID: "e1", DedupKey: "k1",
	}
}

// fakePlatform returns a test server; status controls the HTTP status,
// body the JSON envelope body.
func fakePlatform(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func okBody() string { return `{"errcode":0,"errmsg":"ok"}` }

func TestWecomRobot(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RawQuery
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okBody()))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("wecom_robot", map[string]string{"key": "K1", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Contains(t, gotPath, "key=K1")
	assert.Contains(t, gotBody, "markdown")
	assert.Contains(t, gotBody, "cam-1 离线")

	// 4xx → error, no retry semantics here (dispatcher owns retry)
	ch2, _ := Build("wecom_robot", map[string]string{"key": "K1", "api_base": fakePlatform(t, 400, okBody()).URL})
	require.Error(t, ch2.Send(context.Background(), msg()))

	// platform error envelope
	ch3, _ := Build("wecom_robot", map[string]string{"key": "K1", "api_base": fakePlatform(t, 200, `{"errcode":93000,"errmsg":"invalid"}`).URL})
	require.ErrorContains(t, ch3.Send(context.Background(), msg()), "platform error")

	burst, window := ch.RateLimit()
	assert.Equal(t, 18, burst)
	assert.Equal(t, time.Minute, window)
}

func TestDingtalkRobotSigned(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okBody()))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("dingtalk_robot", map[string]string{
		"token": "T1", "secret": "SEC", "api_base": srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Contains(t, gotQuery, "access_token=T1")
	assert.Contains(t, gotQuery, "timestamp=")
	assert.Contains(t, gotQuery, "sign=")
}

func TestFeishuRobot(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("feishu_robot", map[string]string{"webhook": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "text", payload["msg_type"])

	ch2, _ := Build("feishu_robot", map[string]string{"webhook": fakePlatform(t, 200, `{"code":19021,"msg":"sign match"}`).URL})
	require.Error(t, ch2.Send(context.Background(), msg()))
}

// 飞书加签算法与官方 Python 参考一致：HMAC-SHA256(key=ts+"\n"+secret, msg="") → base64。
// 2026-11-02 对真实机器人实证（probe-1 code 0 / 缺签名 19021）。
func TestFeishuRobotSigned(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("feishu_robot", map[string]string{"webhook": srv.URL, "secret": "SEC"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))

	ts, _ := payload["timestamp"].(string)
	require.NotEmpty(t, ts, "signed mode must carry timestamp (seconds)")
	assert.Len(t, ts, 10, "timestamp must be seconds, not millis")
	sign, _ := payload["sign"].(string)
	mac := hmac.New(sha256.New, []byte(ts+"\n"+"SEC"))
	assert.Equal(t, base64.StdEncoding.EncodeToString(mac.Sum(nil)), sign)

	// 无 secret 时不带签名字段（兼容自定义关键词/IP 白名单模式）
	payload = nil
	ch2, err := Build("feishu_robot", map[string]string{"webhook": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch2.Send(context.Background(), msg()))
	assert.NotContains(t, payload, "sign")
	assert.NotContains(t, payload, "timestamp")
}

// 关键词安全模式：文本不含关键词时追加，保证投递不被 19024 拒。
// 飞书关键词匹配大小写敏感（2026-11-02 实证 "MiBeeBell" 不命中 "bell"）。
func TestFeishuRobotKeyword(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("feishu_robot", map[string]string{"webhook": srv.URL, "keyword": "bell"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	text := payload["content"].(map[string]any)["text"].(string)
	assert.Contains(t, text, "bell", "keyword must be present so Feishu keyword filter passes")

	// 文本已含关键词时不重复追加
	payload = nil
	ch2, err := Build("feishu_robot", map[string]string{"webhook": srv.URL, "keyword": "离线"})
	require.NoError(t, err)
	require.NoError(t, ch2.Send(context.Background(), msg()))
	text2 := payload["content"].(map[string]any)["text"].(string)
	assert.Equal(t, 1, strings.Count(text2, "离线"), "keyword already present must not be appended again")
}

func TestTelegram(t *testing.T) {
	var gotPath string
	var payload map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okBody()))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("telegram", map[string]string{"token": "BOT", "chat_id": "42", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "/botBOT/sendMessage", gotPath)
	assert.Equal(t, "42", payload["chat_id"])
	assert.Equal(t, "HTML", payload["parse_mode"])
}

func TestSlackAndDiscord(t *testing.T) {
	for _, typeName := range []string{"slack_webhook", "discord_webhook"} {
		t.Run(typeName, func(t *testing.T) {
			var payload map[string]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&payload)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}))
			t.Cleanup(srv.Close)

			ch, err := Build(typeName, map[string]string{"url": srv.URL})
			require.NoError(t, err)
			require.NoError(t, ch.Send(context.Background(), msg()))
			assert.Contains(t, payload["text"]+payload["content"], "cam-1 离线")
		})
	}
}

func TestWebhookGenericWithSignature(t *testing.T) {
	var gotSig string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-MiBeeBell-Signature")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("webhook", map[string]string{"url": srv.URL, "secret": "s3cret"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Regexp(t, `^sha256=[0-9a-f]{64}$`, gotSig)
	assert.Equal(t, "e1", gotBody["event_id"])

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(bad.Close)
	ch2, _ := Build("webhook", map[string]string{"url": bad.URL})
	require.ErrorContains(t, ch2.Send(context.Background(), msg()), "http 500")
}

func TestSMTPChannelWithFakeSend(t *testing.T) {
	var gotAddr, gotFrom string
	var gotTo []string
	var gotMail []byte
	ch, err := Build("smtp", map[string]string{
		"host": "smtp.example.com", "port": "465", "username": "u", "password": "p",
		"from": "bell@example.com", "to": "a@x.com, b@x.com",
	})
	require.NoError(t, err)
	sc := ch.(*smtpChannel)
	sc.pool.send = func(addr, user, pass, from string, to []string, mail []byte) error {
		gotAddr, gotFrom, gotTo, gotMail = addr, from, to, mail
		_ = user
		_ = pass
		return nil
	}
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "smtp.example.com:465", gotAddr)
	assert.Equal(t, "bell@example.com", gotFrom)
	assert.Equal(t, []string{"a@x.com", "b@x.com"}, gotTo)
	assert.Contains(t, string(gotMail), "Subject: 【错误】cam-1 离线")
	assert.Contains(t, string(gotMail), "Content-Type: text/html")

	sc.pool.send = func(string, string, string, string, []string, []byte) error { return assert.AnError }
	require.ErrorIs(t, ch.Send(context.Background(), msg()), assert.AnError)
}

func TestScoutPlaceholder(t *testing.T) {
	ch, err := Build("scout", nil)
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	burst, window := ch.RateLimit()
	assert.Equal(t, 1000, burst)
	assert.Equal(t, time.Minute, window)
}

func TestBuildErrors(t *testing.T) {
	_, err := Build("nope", nil)
	require.ErrorContains(t, err, "unknown channel type")

	_, err = Build("wecom_robot", map[string]string{})
	require.ErrorContains(t, err, `config key "key"`)

	// `to` is optional since the #72 follow-up: a per-person-subscription
	// smtp channel has no configured recipients — Send fails explicitly then.
	sc2, err2 := Build("smtp", map[string]string{"host": "h", "from": "f"})
	require.NoError(t, err2, "empty recipients are legal (subscription-only channel)")
	require.Empty(t, sc2.(*smtpChannel).to)
	err2 = sc2.Send(context.Background(), msg())
	require.ErrorContains(t, err2, "no recipients")
}

func TestTypesRegistered(t *testing.T) {
	types := Types()
	for _, want := range []string{
		"wecom_robot", "dingtalk_robot", "feishu_robot", "smtp", "telegram",
		"slack_webhook", "discord_webhook", "webhook", "scout",
		"bark", "ntfy", "pushover", "wecom_app", "twilio", "pagerduty", "opsgenie", "line",
		// v0.3.1 batch
		"qqbot", "gotify", "home_assistant", "mqtt_out", "matrix", "apprise_api",
		"dingtalk_app", "feishu_app", "clawbot", "sms_tencent", "wechat_mp",
		"twilio_voice", "issue",
	} {
		assert.Contains(t, types, want)
	}
}
