package channel

// channel_lift_test.go（覆盖率整改 2026-12-15，目标 ≥90% 包本地覆盖）：
// 补齐既有测试没碰到的分支 —— 各渠道工厂的错误路径（缺必填键 / 坏代理 /
// 默认 api_base）、应用消息渠道取 token 的失败分支（HTTP 5xx / 非 JSON /
// 平台错误信封 / 缺 token / expires_in 过小）、若干 0% 访问器（Name /
// RateLimit）、直连 helper（doPostJSON / doPutJSON / orDefault / eventID /
// *TokenInvalid(nil)）以及 recipients.BuildFor。外发一律打桩到本机
// httptest.Server，绝无真实外呼。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liftClosed 是一个必然连接失败的回环地址（快失败，不是超时）。
const liftClosed = "http://127.0.0.1:1/x"

// jsonDecode 是测试打桩端点里解请求体的便捷封装。
func jsonDecode(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

// errTest 构造一个带指定文本的 error。
func errTest(msg string) error { return errors.New(msg) }

// TestLiftAccessorCoverage 补上 conformance 表漏掉的渠道的 Name/RateLimit
// （此前 wecom_app/twilio/pagerduty/opsgenie/line/bark/ntfy/pushover/
// sms_aliyun 的访问器 0%）。
func TestLiftAccessorCoverage(t *testing.T) {
	closed := liftClosed
	cases := []struct {
		typ, want string
		cfg       map[string]string
	}{
		{"wecom_app", "wecom_app", map[string]string{"corpid": "C", "secret": "S", "agentid": "1", "api_base": closed}},
		{"twilio", "twilio", map[string]string{"account_sid": "AC", "auth_token": "T", "from": "+1500", "to": "+8600", "api_base": closed}},
		{"pagerduty", "pagerduty", map[string]string{"routing_key": "RK", "api_base": closed}},
		{"opsgenie", "opsgenie", map[string]string{"api_key": "GK", "api_base": closed}},
		{"line", "line", map[string]string{"token": "LT", "to": "U1", "api_base": closed}},
		{"bark", "bark", map[string]string{}},
		{"ntfy", "ntfy", map[string]string{}},
		{"pushover", "pushover", map[string]string{"token": "TK"}},
		{"sms_aliyun", "sms_aliyun", map[string]string{
			"access_key_id": "AK", "access_key_secret": "SK", "sign_name": "S",
			"template_code": "T", "to": "138", "api_base": closed}},
		{"bell-forward", "bell-forward", map[string]string{"url": closed}},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			ch, err := Build(tc.typ, tc.cfg)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ch.Name())
			burst, window := ch.RateLimit()
			assert.Greater(t, burst, 0)
			assert.Greater(t, int64(window), int64(0))
		})
	}
}

// TestLiftBuildErrorPaths 各渠道工厂的错误分支：缺必填键、坏代理 URL。
func TestLiftBuildErrorPaths(t *testing.T) {
	cases := []struct {
		typ     string
		cfg     map[string]string
		wantErr string
	}{
		{"wecom_app", map[string]string{}, `config key "corpid"`},
		{"wecom_app", map[string]string{"corpid": "C"}, `config key "secret"`},
		{"wecom_app", map[string]string{"corpid": "C", "secret": "S", "agentid": "1", "proxy": "://bad"}, "proxy"},
		{"twilio", map[string]string{}, `config key "account_sid"`},
		{"twilio", map[string]string{"account_sid": "AC"}, `config key "auth_token"`},
		{"twilio", map[string]string{"account_sid": "AC", "auth_token": "T"}, `config key "from"`},
		{"twilio", map[string]string{"account_sid": "AC", "auth_token": "T", "from": "F", "proxy": "://bad"}, "proxy"},
		{"pagerduty", map[string]string{}, `config key "routing_key"`},
		{"pagerduty", map[string]string{"routing_key": "RK", "proxy": "://bad"}, "proxy"},
		{"opsgenie", map[string]string{}, `config key "api_key"`},
		{"opsgenie", map[string]string{"api_key": "GK", "proxy": "://bad"}, "proxy"},
		{"line", map[string]string{}, `config key "token"`},
		{"line", map[string]string{"token": "LT", "proxy": "://bad"}, "proxy"},
		{"bark", map[string]string{"proxy": "://bad"}, "proxy"},
		{"ntfy", map[string]string{"proxy": "://bad"}, "proxy"},
		{"pushover", map[string]string{}, `config key "token"`},
		{"pushover", map[string]string{"token": "TK", "proxy": "://bad"}, "proxy"},
		{"gotify", map[string]string{}, `config key "server"`},
		{"gotify", map[string]string{"server": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"home_assistant", map[string]string{"server": "http://127.0.0.1:1/x", "token": "T", "proxy": "://bad"}, "proxy"},
		{"matrix", map[string]string{"server": "http://127.0.0.1:1/x", "token": "T", "proxy": "://bad"}, "proxy"},
		{"apprise_api", map[string]string{"url": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"webhook", map[string]string{"url": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"smtp", map[string]string{"accounts_json": "not-json"}, "accounts_json"},
		{"wecom_robot", map[string]string{}, `config key "key"`},
		{"wecom_robot", map[string]string{"key": "K", "proxy": "://bad"}, "proxy"},
		{"dingtalk_robot", map[string]string{}, `config key "token"`},
		{"dingtalk_robot", map[string]string{"token": "T", "proxy": "://bad"}, "proxy"},
		{"telegram", map[string]string{}, `config key "token"`},
		{"telegram", map[string]string{"token": "T", "proxy": "://bad"}, "proxy"},
		{"feishu_robot", map[string]string{}, `config key "webhook"`},
		{"feishu_robot", map[string]string{"webhook": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"slack_webhook", map[string]string{}, `config key "url"`},
		{"slack_webhook", map[string]string{"url": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"discord_webhook", map[string]string{}, `config key "url"`},
		{"discord_webhook", map[string]string{"url": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
		{"dingtalk_app", map[string]string{}, `config key "app_key"`},
		{"dingtalk_app", map[string]string{"app_key": "K", "secret": "S", "agent_id": "1", "proxy": "://bad"}, "proxy"},
		{"feishu_app", map[string]string{"app_id": "A", "secret": "S", "proxy": "://bad"}, "proxy"},
		{"qqbot", map[string]string{"app_id": "A", "secret": "S", "proxy": "://bad"}, "proxy"},
		{"wechat_mp", map[string]string{}, `config key "appid"`},
		{"wechat_mp", map[string]string{"appid": "W", "secret": "S"}, `config key "template_id"`},
		{"wechat_mp", map[string]string{"appid": "W", "secret": "S", "template_id": "T", "data": `{}`, "proxy": "://bad"}, "proxy"},
		{"issue", map[string]string{"provider": "github", "repo": "o/r", "token": "T", "proxy": "://bad"}, "proxy"},
		{"sms_aliyun", map[string]string{
			"access_key_id": "AK", "access_key_secret": "SK", "sign_name": "S",
			"template_code": "T", "proxy": "://bad"}, "proxy"},
		{"sms_tencent", map[string]string{"secret_id": "ID", "secret_key": "K"}, `config key "sdk_app_id"`},
		{"sms_tencent", map[string]string{"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A"}, `config key "sign_name"`},
		{"sms_tencent", map[string]string{"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A", "sign_name": "S"}, `config key "template_id"`},
		{"sms_tencent", map[string]string{
			"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A", "sign_name": "S",
			"template_id": "T", "proxy": "://bad"}, "proxy"},
		{"twilio_voice", map[string]string{}, `config key "account_sid"`},
		{"twilio_voice", map[string]string{"account_sid": "AC", "auth_token": "T", "from": "F", "proxy": "://bad"}, "proxy"},
		{"bell-forward", map[string]string{"url": "http://127.0.0.1:1/x", "proxy": "://bad"}, "proxy"},
	}
	for _, tc := range cases {
		t.Run(tc.typ+"/"+tc.wantErr, func(t *testing.T) {
			_, err := Build(tc.typ, tc.cfg)
			require.Error(t, err, "%s: expected a build error", tc.typ)
			// 部分工厂对 newHTTPClient 的错误原样透传（不带 "proxy" 字样）
			if !strings.Contains(err.Error(), tc.wantErr) && !strings.Contains(err.Error(), "missing protocol scheme") {
				t.Fatalf("error %q contains neither %q nor the raw proxy parse error", err, tc.wantErr)
			}
		})
	}
}

// TestLiftDefaultAPIBase 不配 api_base 时各渠道回落官方默认地址 —— 只构建
// 不发送（默认地址是真实端点）。
func TestLiftDefaultAPIBase(t *testing.T) {
	cases := []struct {
		name string
		typ  string
		cfg  map[string]string
	}{
		{"wecom_app", "wecom_app", map[string]string{"corpid": "C", "secret": "S", "agentid": "1"}},
		{"twilio", "twilio", map[string]string{"account_sid": "AC", "auth_token": "T", "from": "F"}},
		{"pagerduty", "pagerduty", map[string]string{"routing_key": "RK"}},
		{"opsgenie", "opsgenie", map[string]string{"api_key": "GK"}},
		{"line", "line", map[string]string{"token": "LT"}},
		{"pushover", "pushover", map[string]string{"token": "TK"}},
		{"wecom_robot", "wecom_robot", map[string]string{"key": "K"}},
		{"telegram", "telegram", map[string]string{"token": "T"}},
		{"dingtalk_robot", "dingtalk_robot", map[string]string{"token": "T"}},
		{"dingtalk_app", "dingtalk_app", map[string]string{"app_key": "K", "secret": "S", "agent_id": "1"}},
		{"feishu_app", "feishu_app", map[string]string{"app_id": "A", "secret": "S"}},
		{"qqbot", "qqbot", map[string]string{"app_id": "A", "secret": "S"}},
		{"wechat_mp", "wechat_mp", map[string]string{"appid": "W", "secret": "S", "template_id": "T", "data": `{}`}},
		{"issue-github-default", "issue", map[string]string{"repo": "o/r", "token": "T"}},
		{"issue-gitlab-default", "issue", map[string]string{"provider": "gitlab", "project_id": "9", "token": "T"}},
		{"sms_tencent", "sms_tencent", map[string]string{
			"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A", "sign_name": "S", "template_id": "T"}},
		{"twilio_voice", "twilio_voice", map[string]string{"account_sid": "AC", "auth_token": "T", "from": "F"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch, err := Build(tc.typ, tc.cfg)
			require.NoError(t, err)
			require.NotNil(t, ch)
		})
	}
}

// ── 应用消息渠道：取 token 的失败分支 ────────────────────────────────

// liftTokenPath 按渠道类型判断是否取 token 的请求。
func liftTokenPath(typ, path string) bool {
	switch typ {
	case "wecom_app", "dingtalk_app":
		return strings.Contains(path, "/gettoken")
	case "wechat_mp":
		return strings.Contains(path, "/cgi-bin/token")
	case "feishu_app":
		return strings.Contains(path, "tenant_access_token")
	case "qqbot":
		return strings.Contains(path, "getAppAccessToken")
	}
	return false
}

// liftTokenOK / liftSendOK 各渠道的取 token 成功信封与发消息成功信封。
func liftTokenOK(typ string) string {
	switch typ {
	case "feishu_app":
		return `{"code":0,"tenant_access_token":"TKN","expire":7200}`
	case "qqbot":
		return `{"access_token":"TKN","expires_in":"7200"}`
	case "wechat_mp":
		return `{"access_token":"TKN","expires_in":7200}`
	default: // wecom_app / dingtalk_app
		return `{"errcode":0,"access_token":"TKN","expires_in":7200}`
	}
}

func liftSendOK(typ string) string {
	if typ == "feishu_app" {
		return `{"code":0}`
	}
	if typ == "qqbot" {
		return `{}`
	}
	return `{"errcode":0,"errmsg":"ok"}`
}

// TestLiftAppTokenFetchErrors 表驱动打桩取 token 的五种失败：HTTP 5xx、
// 非 JSON、平台错误信封、缺 token 字段、expires_in 过小/缺失，以及断连
// （127.0.0.1:1）与非法 api_base（NewRequest 失败）。
func TestLiftAppTokenFetchErrors(t *testing.T) {
	base := func(typ string) map[string]string {
		switch typ {
		case "wecom_app":
			return map[string]string{"corpid": "C", "secret": "S", "agentid": "1", "to_user": "u1"}
		case "dingtalk_app":
			return map[string]string{"app_key": "K", "secret": "S", "agent_id": "1", "to_user": "u1"}
		case "feishu_app":
			return map[string]string{"app_id": "A", "secret": "S", "receive_id": "r1"}
		case "wechat_mp":
			return map[string]string{"appid": "W", "secret": "S", "template_id": "T", "touser": "o1", "data": `{"thing1":{"value":"${content}"}}`}
		case "qqbot":
			return map[string]string{"app_id": "A", "secret": "S", "openid": "u1"}
		}
		return nil
	}
	cases := []struct {
		name    string
		typ     string
		token   func(*http.Request) (int, string) // nil → 默认成功信封
		apiBase string                            // "" → 打桩服务器; "closed"/"bad" → 特殊地址
		wantErr string                            // "" → 期望发送成功
	}{
		{"wecom-http500", "wecom_app", func(*http.Request) (int, string) { return 500, "boom" }, "", "http 500"},
		{"wecom-badjson", "wecom_app", func(*http.Request) (int, string) { return 200, "not-json{" }, "", "gettoken decode"},
		{"wecom-errcode", "wecom_app", func(*http.Request) (int, string) { return 200, `{"errcode":40014,"errmsg":"invalid"}` }, "", "40014"},
		{"wecom-small-exp", "wecom_app", func(*http.Request) (int, string) { return 200, `{"errcode":0,"access_token":"TKN","expires_in":90}` }, "", ""},
		{"wecom-closed", "wecom_app", nil, "closed", "gettoken:"},
		{"wecom-badbase", "wecom_app", nil, "bad", "build request"},

		{"dingtalk-http500", "dingtalk_app", func(*http.Request) (int, string) { return 502, "gw" }, "", "http 502"},
		{"dingtalk-badjson", "dingtalk_app", func(*http.Request) (int, string) { return 200, "not-json{" }, "", "gettoken decode"},
		{"dingtalk-errcode", "dingtalk_app", func(*http.Request) (int, string) { return 200, `{"errcode":61,"errmsg":"bad appkey"}` }, "", "code 61"},
		{"dingtalk-notoken", "dingtalk_app", func(*http.Request) (int, string) { return 200, `{"errcode":0}` }, "", "no access_token"},
		{"dingtalk-exp0", "dingtalk_app", func(*http.Request) (int, string) { return 200, `{"errcode":0,"access_token":"TKN"}` }, "", ""},
		{"dingtalk-small-exp", "dingtalk_app", func(*http.Request) (int, string) { return 200, `{"errcode":0,"access_token":"TKN","expires_in":90}` }, "", ""},
		{"dingtalk-closed", "dingtalk_app", nil, "closed", "dingtalk_app gettoken:"},
		{"dingtalk-badbase", "dingtalk_app", nil, "bad", "build request"},

		{"feishu-badjson", "feishu_app", func(*http.Request) (int, string) { return 200, "not-json{" }, "", "gettoken decode"},
		{"feishu-errcode", "feishu_app", func(*http.Request) (int, string) { return 200, `{"code":99991663,"msg":"token expired"}` }, "", "99991663"},
		{"feishu-notoken", "feishu_app", func(*http.Request) (int, string) { return 200, `{"code":0}` }, "", "no tenant_access_token"},
		{"feishu-exp0", "feishu_app", func(*http.Request) (int, string) { return 200, `{"code":0,"tenant_access_token":"TKN"}` }, "", ""},
		{"feishu-small-exp", "feishu_app", func(*http.Request) (int, string) { return 200, `{"code":0,"tenant_access_token":"TKN","expire":90}` }, "", ""},
		{"feishu-closed", "feishu_app", nil, "closed", "feishu_app gettoken:"},

		{"wechat-http500", "wechat_mp", func(*http.Request) (int, string) { return 500, "boom" }, "", "http 500"},
		{"wechat-badjson", "wechat_mp", func(*http.Request) (int, string) { return 200, "not-json{" }, "", "gettoken decode"},
		{"wechat-errcode", "wechat_mp", func(*http.Request) (int, string) { return 200, `{"errcode":40001,"errmsg":"invalid credential"}` }, "", "errcode 40001"},
		{"wechat-notoken", "wechat_mp", func(*http.Request) (int, string) { return 200, `{"errcode":0}` }, "", "no access_token"},
		{"wechat-exp0", "wechat_mp", func(*http.Request) (int, string) { return 200, `{"access_token":"TKN"}` }, "", ""},
		{"wechat-small-exp", "wechat_mp", func(*http.Request) (int, string) { return 200, `{"access_token":"TKN","expires_in":90}` }, "", ""},
		{"wechat-closed", "wechat_mp", nil, "closed", "wechat_mp gettoken:"},
		{"wechat-badbase", "wechat_mp", nil, "bad", "build request"},

		{"qqbot-badjson", "qqbot", func(*http.Request) (int, string) { return 200, "not-json{" }, "", "gettoken decode"},
		{"qqbot-notoken", "qqbot", func(*http.Request) (int, string) { return 200, `{"expires_in":"7200"}` }, "", "no access_token"},
		{"qqbot-small-exp", "qqbot", func(*http.Request) (int, string) { return 200, `{"access_token":"TKN","expires_in":"90"}` }, "", ""},
		{"qqbot-closed", "qqbot", nil, "closed", "qqbot gettoken:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if liftTokenPath(tc.typ, r.URL.Path) {
					code, body := 200, liftTokenOK(tc.typ)
					if tc.token != nil {
						code, body = tc.token(r)
					}
					w.WriteHeader(code)
					_, _ = w.Write([]byte(body))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(liftSendOK(tc.typ)))
			}))
			t.Cleanup(srv.Close)

			cfg := base(tc.typ)
			switch tc.apiBase {
			case "closed":
				cfg["api_base"] = liftClosed
			case "bad":
				cfg["api_base"] = "://bad"
			default:
				cfg["api_base"] = srv.URL
			}
			ch, err := Build(tc.typ, cfg)
			require.NoError(t, err)
			err = ch.Send(context.Background(), msg())
			if tc.wantErr == "" {
				require.NoError(t, err, "token expires_in 边界应回落且发送成功")
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// ── 推送/短信渠道零散分支 ────────────────────────────────────────────

func TestLiftBarkSoundAndNtfyTags(t *testing.T) {
	var barkBody map[string]any
	bark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jsonDecode(r, &barkBody)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(bark.Close)
	ch, err := Build("bark", map[string]string{"key": "K", "sound": "bell", "server": bark.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "bell", barkBody["sound"], "配置了 sound 就必须下发")

	m := msg()
	m.Severity = bellapi.SeverityWarning
	var ntfyBody map[string]any
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jsonDecode(r, &ntfyBody)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(ntfy.Close)
	nch, err := Build("ntfy", map[string]string{"topic": "t", "server": ntfy.URL})
	require.NoError(t, err)
	require.NoError(t, nch.Send(context.Background(), m))
	assert.Equal(t, []any{"warning"}, ntfyBody["tags"], "warning → warning 标签")

	ntfyBody = nil
	m.Severity = bellapi.SeverityInfo
	require.NoError(t, nch.Send(context.Background(), m))
	assert.Equal(t, []any{"information_source"}, ntfyBody["tags"], "info → 默认标签")
}

func TestLiftPushoverSoundAndTransportErrors(t *testing.T) {
	var form map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = map[string]any{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("pushover", map[string]string{
		"token": "TK", "user": "U", "sound": "siren", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "siren", form["sound"], "配置了 sound 就必须下发")

	bad, err := Build("pushover", map[string]string{"token": "TK", "user": "U", "api_base": "://bad"})
	require.NoError(t, err)
	require.ErrorContains(t, bad.Send(context.Background(), msg()), "build request")

	closed, err := Build("pushover", map[string]string{"token": "TK", "user": "U", "api_base": liftClosed})
	require.NoError(t, err)
	require.ErrorContains(t, closed.Send(context.Background(), msg()), "post:")
}

func TestLiftTwilioTransportErrors(t *testing.T) {
	bad, err := Build("twilio", map[string]string{
		"account_sid": "AC", "auth_token": "T", "from": "F", "to": "+2", "api_base": "://bad"})
	require.NoError(t, err)
	require.ErrorContains(t, bad.Send(context.Background(), msg()), "build request")

	closed, err := Build("twilio", map[string]string{
		"account_sid": "AC", "auth_token": "T", "from": "F", "to": "+2", "api_base": liftClosed})
	require.NoError(t, err)
	require.ErrorContains(t, closed.Send(context.Background(), msg()), "post:")

	vbad, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC", "auth_token": "T", "from": "F", "to": "+2", "api_base": "://bad"})
	require.NoError(t, err)
	require.ErrorContains(t, vbad.Send(context.Background(), msg()), "build request")

	vclosed, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC", "auth_token": "T", "from": "F", "to": "+2", "api_base": liftClosed})
	require.NoError(t, err)
	require.ErrorContains(t, vclosed.Send(context.Background(), msg()), "post:")
}

func TestLiftSMSAliyunTransportErrors(t *testing.T) {
	cfg := func(apiBase string) map[string]string {
		return map[string]string{
			"access_key_id": "AK", "access_key_secret": "SK", "sign_name": "S",
			"template_code": "T", "to": "138", "api_base": apiBase}
	}
	bad, err := Build("sms_aliyun", cfg("://bad"))
	require.NoError(t, err)
	require.ErrorContains(t, bad.Send(context.Background(), msg()), "sms_aliyun: request:")

	closed, err := Build("sms_aliyun", cfg(liftClosed))
	require.NoError(t, err)
	require.ErrorContains(t, closed.Send(context.Background(), msg()), "sms_aliyun: request:")
}

func TestLiftSMSTencentSendVariants(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jsonDecode(r, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"Response":{"SendStatusSet":[{"Code":"Ok"}]}}`))
	}))
	t.Cleanup(srv.Close)
	cfg := func(apiBase string) map[string]string {
		return map[string]string{
			"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A", "sign_name": "S",
			"template_id": "T", "to": "138", "api_base": apiBase}
	}
	ch, err := Build("sms_tencent", cfg(srv.URL))
	require.NoError(t, err)

	// 恢复通知：内容带「已恢复」前缀
	m := msg()
	m.Resolved = true
	require.NoError(t, ch.Send(context.Background(), m))
	paramSet := gotBody["TemplateParamSet"].([]any)
	assert.Contains(t, paramSet[0].(string), "已恢复", "恢复通知必须带恢复前缀")

	// 超长内容按 rune 截断到 499+…
	gotBody = nil
	long := msg()
	long.Title = strings.Repeat("标", 600)
	long.Body = ""
	require.NoError(t, ch.Send(context.Background(), long))
	paramSet = gotBody["TemplateParamSet"].([]any)
	content := paramSet[0].(string)
	assert.Equal(t, 500, len([]rune(content)), "超长内容必须 rune 截断到 499+…")
	assert.True(t, strings.HasSuffix(content, "…"))

	// 非 JSON 响应
	notJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not-json{"))
	}))
	t.Cleanup(notJSON.Close)
	nj, err := Build("sms_tencent", cfg(notJSON.URL))
	require.NoError(t, err)
	require.ErrorContains(t, nj.Send(context.Background(), msg()), "response not JSON")

	// 平台 Error 信封 → tc3Classify
	errEnv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"bad sig"}}}`))
	}))
	t.Cleanup(errEnv.Close)
	ee, err := Build("sms_tencent", cfg(errEnv.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ee.Send(context.Background(), msg()), "AuthFailure.SignatureFailure")

	// 空SendStatusSet
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Response":{}}`))
	}))
	t.Cleanup(empty.Close)
	em, err := Build("sms_tencent", cfg(empty.URL))
	require.NoError(t, err)
	require.ErrorContains(t, em.Send(context.Background(), msg()), "carries no send status")

	// NewRequest 失败（非法 api_base）与连接失败
	bad, err := Build("sms_tencent", cfg("://bad"))
	require.NoError(t, err)
	require.ErrorContains(t, bad.Send(context.Background(), msg()), "build request")

	closed, err := Build("sms_tencent", cfg(liftClosed))
	require.NoError(t, err)
	require.ErrorContains(t, closed.Send(context.Background(), msg()), "sms_tencent: post:")
}

// ── bell-forward 零散分支 ───────────────────────────────────────────

func TestLiftBellForwardTagsAndRecovery(t *testing.T) {
	var envelope map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jsonDecode(r, &envelope)
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("bell-forward", map[string]string{
		"url": srv.URL, "source": "nvr", "tags": "region=cn, team=bee"})
	require.NoError(t, err)
	fwd := ch.(*bellForwardChannel)
	assert.Equal(t, "cn", fwd.selector.Tags["region"])
	assert.Equal(t, "bee", fwd.selector.Tags["team"], "键值两侧空格都要裁掉")

	// 带过滤器的恢复转发：resolved 标记 + ResolvedAt 进事件匹配
	m := msg()
	m.Source = "nvr"
	m.Tags = map[string]string{"region": "cn", "team": "bee"} // 与 selector 对齐
	m.Resolved = true
	m.DedupKey = "" // 触发 AutoDedupKey 回落
	require.NoError(t, ch.Send(context.Background(), m))
	assert.Equal(t, true, envelope["resolved"])
	assert.Contains(t, envelope["dedup_key"].(string), "bell/", "站点前缀必须拼进 dedup_key")
	assert.Equal(t, "custom", envelope["type"], "空 type 回落 custom")

	assert.Equal(t, "x", orDefault("", "x"))
	assert.Equal(t, "x", orDefault("  ", "x"))
	assert.Equal(t, "v", orDefault("v", "x"))
}

// ── webhook / 直连 helper / 收件人覆写 ──────────────────────────────

func TestLiftWebhookTransportError(t *testing.T) {
	ch, err := Build("webhook", map[string]string{"url": liftClosed})
	require.NoError(t, err)
	require.Error(t, ch.Send(context.Background(), msg()))
}

func TestLiftSMTPSetBodyRenderer(t *testing.T) {
	prev := bodyRenderer
	t.Cleanup(func() { bodyRenderer = prev })
	SetBodyRenderer(func(bellapi.RenderedMessage) string { return "<html>lift</html>" })
	ch, err := Build("smtp", map[string]string{"host": "h", "from": "f", "to": "a@x"})
	require.NoError(t, err)
	sc := ch.(*smtpChannel)
	var mail string
	sc.pool.send = func(_, _, _ string, _ string, _ []string, m []byte) error {
		mail = string(m)
		return nil
	}
	require.NoError(t, sc.Send(context.Background(), msg()))
	assert.Contains(t, mail, "<html>lift</html>")
}

func TestLiftDirectHelpers(t *testing.T) {
	assert.False(t, dingTalkTokenInvalid(nil))
	assert.False(t, qqbotTokenInvalid(nil))
	assert.False(t, wechatMPTokenInvalid(nil))
	assert.False(t, feishuAppNeedsRefresh(nil))
	assert.True(t, dingTalkTokenInvalid(errTest("x code 60103 y")))
	assert.True(t, qqbotTokenInvalid(errTest("http 401: qqbot")))
	assert.True(t, wechatMPTokenInvalid(errTest("errcode 42001")))
	assert.True(t, feishuAppNeedsRefresh(errTest("code 99991663: nope")))

	assert.Empty(t, clawMessage{}.eventID(), "三个 id 全空 → 空串")

	_, err := doPostJSON(context.Background(), &http.Client{}, "://bad", map[string]string{}, nil)
	require.ErrorContains(t, err, "build request")
	err = doPutJSON(context.Background(), &http.Client{}, "://bad", map[string]string{}, nil)
	require.ErrorContains(t, err, "build request")
	err = doPutJSON(context.Background(), &http.Client{}, liftClosed, map[string]string{}, nil)
	require.ErrorContains(t, err, "put:")
}

func TestLiftRecipientsBuildFor(t *testing.T) {
	// 空白覆写不落键 + nil base 也安全
	got, err := ApplyOverrides("ntfy", nil, map[string]string{"topic": "t"})
	require.NoError(t, err)
	assert.Equal(t, "t", got["topic"])

	// BuildFor：覆写后的配置真正进了渠道实例（token 覆写送达打桩端点）
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "TK2", r.URL.Query().Get("token"), "订阅者覆写的 token 必须生效")
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := BuildFor("gotify", map[string]string{"server": srv.URL}, map[string]string{"token": "TK2"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))

	// 非收件人字段禁止覆写
	_, err = BuildFor("gotify", map[string]string{"server": srv.URL}, map[string]string{"server": "http://evil.example"})
	require.ErrorContains(t, err, "not a recipient field")
}
