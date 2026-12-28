package channelurl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAppriseShoutrrrURLs(t *testing.T) {
	cases := []struct {
		raw  string
		typ  string
		want map[string]string
	}{
		{"discord://123/abc", "discord_webhook", map[string]string{"url": "https://discord.com/api/webhooks/123/abc"}},
		{"slack://A/B/C", "slack_webhook", map[string]string{"url": "https://hooks.slack.com/services/A/B/C"}},
		{"tgram://bot123/456", "telegram", map[string]string{"token": "bot123", "chat_id": "456"}},
		{"ntfy://ntfy.example.com/ops?token=tk", "ntfy", map[string]string{"server": "https://ntfy.example.com", "topic": "ops", "token": "tk"}},
		{"bark://devkey@api.day.app", "bark", map[string]string{"key": "devkey", "server": "https://api.day.app"}},
		{"pushover://apptok@userkey", "pushover", map[string]string{"token": "apptok", "user": "userkey"}},
		{"smtp://user:pass@mail.example.com:587?from=bell@example.com&to=ops@example.com", "smtp", map[string]string{"host": "mail.example.com", "port": "587", "username": "user", "password": "pass", "from": "bell@example.com", "to": "ops@example.com"}},
		{"webhook://hooks.example.com/bell", "webhook", map[string]string{"url": "https://hooks.example.com/bell"}},
		{"wecom://robot-key", "wecom_robot", map[string]string{"key": "robot-key"}},
		{"dingtalk://tok?secret=SEC", "dingtalk_robot", map[string]string{"token": "tok", "secret": "SEC"}},
		{"feishu://ftok", "feishu_robot", map[string]string{"webhook": "https://open.feishu.cn/open-apis/bot/v2/hook/ftok"}},
		{"pagerduty://rk123", "pagerduty", map[string]string{"routing_key": "rk123"}},
		{"opsgenie://ok123", "opsgenie", map[string]string{"api_key": "ok123"}},
		{"twilio://sid:sec@+100/+200", "twilio", map[string]string{"account_sid": "sid", "auth_token": "sec", "from": "+100", "to": "+200"}},
		{"line://ltok?to=U123", "line", map[string]string{"token": "ltok", "to": "U123"}},
	}
	for _, c := range cases {
		d, err := Parse(c.raw)
		require.NoError(t, err, c.raw)
		assert.Equal(t, c.typ, d.Type, c.raw)
		for k, v := range c.want {
			assert.Equal(t, v, d.Config[k], c.raw+" "+k)
		}
	}
}

func TestBellRoundTripAndUnsupported(t *testing.T) {
	d, err := Parse("bell://webhook?secret=***&url=https%3A%2F%2Fexample.com%2Fhook")
	require.NoError(t, err)
	assert.Equal(t, "webhook", d.Type)
	assert.Equal(t, "https://example.com/hook", d.Config["url"])
	out := Format("ntfy", map[string]string{"server": "https://n", "topic": "ops", "token": "secret"}, map[string]bool{"token": true})
	assert.Contains(t, out, "bell://ntfy?")
	assert.Contains(t, out, "topic=ops")
	assert.Contains(t, out, "token=%2A%2A%2A")
	back, err := Parse(out)
	require.NoError(t, err)
	assert.Equal(t, "ntfy", back.Type)
	for _, bad := range []string{"", "gotify://h/tok", "matrix://u:p@h/r", "unknown://x", "discord://onlyone"} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
