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

func TestParseCoverageBranches(t *testing.T) {
	ok := []struct{ raw, typ string }{
		{"bell://webhook?url=http%3A%2F%2Fx", "webhook"},
		{"json://hooks.example/bell?secret=s", "webhook"},
		{"form://hooks.example/bell", "webhook"},
		{"generic+http://h/p", "webhook"},
		{"generic+https://h/p", "webhook"},
		{"discord://id@host/tok", "discord_webhook"},
		{"discord://host/tok", "discord_webhook"},
		{"slack://tokenA@host/tokenB/tokenC", "slack_webhook"},
		{"telegram://bot@telegram?chats=123", "telegram"},
		{"tgram://b/9", "telegram"},
		{"nginx://ignored", ""},
		{"ntfys://ntfy.example/topic", "ntfy"},
		{"ntfy://user:pass@ntfy.example/topic", "ntfy"},
		{"ntfy://topic@ntfy.example", "ntfy"},
		{"bark://host/key/grp", "bark"},
		{"bark://key@api.day.app?group=g", "bark"},
		{"pushover://tok:user@h", "pushover"},
		{"smtps://u:p@mail.example:465?from=a@b&to=c@d", "smtp"},
		{"smtp://user@mail.example?from=a@b&to=c@d", "smtp"},
		{"feishu://https://open.feishu.cn/open-apis/bot/v2/hook/tok", "feishu_robot"},
		{"lark://tok?secret=s", "feishu_robot"},
		{"wecom://h/key", "wecom_robot"},
		{"dingtalk://tok", "dingtalk_robot"},
		{"line://tok@h?to=U1", "line"},
		{"line://h", "line"},
		{"twilio://sid:sec@+1/+2", "twilio"},
		{"pagerduty://rk", "pagerduty"},
		{"opsgenie://key", "opsgenie"},
		{"webhook://hooks.example/bell?secret=abc", "webhook"},
		{"webhook://h/x", "webhook"},
	}
	for _, c := range ok {
		d, err := Parse(c.raw)
		if c.typ == "" {
			assert.Error(t, err, c.raw)
			continue
		}
		if assert.NoError(t, err, c.raw) {
			assert.Equal(t, c.typ, d.Type, c.raw)
		}
	}
	bad := []string{
		"bell://", "bell://webhook", "discord://only", "slack://a/b", "tgram://", "ntfy://hostonly",
		"bark://", "pushover://tokonly", "smtp://h?to=c@d", "smtp://h?from=a@b", "smtp://",
		"feishu://", "wecom://", "dingtalk://", "line://", "twilio://sid:sec@only",
		"mailto://a@b.example", "pagerduty://", "opsgenie://", "gotify://h/tok", "matrix://u:p@h/r", "unknown://x",
	}
	for _, b := range bad {
		_, err := Parse(b)
		assert.Error(t, err, b)
	}
	out := Format("webhook", map[string]string{"url": "http://x", "secret": "s"}, map[string]bool{"secret": true})
	assert.Contains(t, out, "secret=%2A%2A%2A")
}
