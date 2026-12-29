package channel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// every adapter satisfies the interface and declares a sane rate limit
func TestAllAdaptersInterfaceConformance(t *testing.T) {
	builds := map[string]map[string]string{
		"wecom_robot":     {"key": "K", "api_base": "http://127.0.0.1:1/x"},
		"dingtalk_robot":  {"token": "T", "api_base": "http://127.0.0.1:1/x"},
		"feishu_robot":    {"webhook": "http://127.0.0.1:1/x"},
		"smtp":            {"host": "h", "from": "f", "to": "a@x"},
		"telegram":        {"token": "T", "chat_id": "1", "api_base": "http://127.0.0.1:1/x"},
		"slack_webhook":   {"url": "http://127.0.0.1:1/x"},
		"discord_webhook": {"url": "http://127.0.0.1:1/x"},
		"webhook":         {"url": "http://127.0.0.1:1/x"},
		"scout":           {},
		// v0.4 batch
		"qqbot":           {"app_id": "A", "secret": "S", "api_base": "http://127.0.0.1:1/x"},
		"gotify":          {"server": "http://127.0.0.1:1/x"},
		"home_assistant":  {"server": "http://127.0.0.1:1/x", "token": "T"},
		"mqtt_out":        {"broker": "tcp://127.0.0.1:1"},
		"matrix":          {"server": "http://127.0.0.1:1/x", "token": "T"},
		"apprise_api":     {"url": "http://127.0.0.1:1/x"},
		"dingtalk_app":    {"app_key": "K", "secret": "S", "agent_id": "1", "api_base": "http://127.0.0.1:1/x"},
		"feishu_app":      {"app_id": "A", "secret": "S", "api_base": "http://127.0.0.1:1/x"},
		"clawbot":         {"app_id": "A", "secret": "S", "api_base": "http://127.0.0.1:1/x"},
		"sms_tencent":     {"secret_id": "ID", "secret_key": "K", "sdk_app_id": "A", "sign_name": "S", "template_id": "T", "api_base": "http://127.0.0.1:1/x"},
		"wechat_mp":       {"appid": "W", "secret": "S", "template_id": "T", "data": `{"thing1":{"value":"${content}"}}`, "api_base": "http://127.0.0.1:1/x"},
		"twilio_voice":    {"account_sid": "AC", "auth_token": "T", "from": "+15000000000", "api_base": "http://127.0.0.1:1/x"},
		"issue":           {"provider": "github", "repo": "o/r", "token": "T", "api_base": "http://127.0.0.1:1/x"},
	}
	for typeName, cfg := range builds {
		t.Run(typeName, func(t *testing.T) {
			ch, err := Build(typeName, cfg)
			require.NoError(t, err)
			assert.Equal(t, typeName, ch.Name())
			burst, window := ch.RateLimit()
			assert.Greater(t, burst, 0)
			assert.Greater(t, int64(window), int64(0))
		})
	}
}
