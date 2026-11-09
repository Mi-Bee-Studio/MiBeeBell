package channel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every channel type with a per-person address declares it, and only
// types that are actually registered do.
func TestRecipientKeysDeclared(t *testing.T) {
	want := map[string][]string{
		"ntfy": {"topic"}, "bark": {"key"}, "pushover": {"user"}, "smtp": {"to"},
		"telegram": {"chat_id"}, "wecom_app": {"to_user"}, "twilio": {"to"}, "line": {"to"},
		"webhook": {"url"},
	}
	for typ, keys := range want {
		assert.Equal(t, keys, RecipientKeys(typ), typ)
	}
	for _, typ := range []string{"wecom_robot", "dingtalk_robot", "feishu_robot", "slack_webhook",
		"discord_webhook", "pagerduty", "opsgenie", "scout", "nope"} {
		assert.Empty(t, RecipientKeys(typ), "%s has no per-person address", typ)
	}
	all := AllRecipientKeys()
	registered := map[string]bool{}
	for _, typ := range Types() {
		registered[typ] = true
	}
	for typ := range all {
		assert.True(t, registered[typ], "%s is not a registered channel type", typ)
	}
	all["ntfy"][0] = "mutated"
	assert.Equal(t, []string{"topic"}, RecipientKeys("ntfy"), "callers get copies")
}

func TestApplyOverrides(t *testing.T) {
	base := map[string]string{"server": "https://ntfy.example", "topic": "ops", "token": "t0"}

	got, err := ApplyOverrides("ntfy", base, map[string]string{"topic": "zhang"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"server": "https://ntfy.example", "topic": "zhang", "token": "t0"}, got)
	assert.Equal(t, "ops", base["topic"], "the channel's own config is never mutated")

	got, err = ApplyOverrides("ntfy", base, map[string]string{"topic": "  "})
	require.NoError(t, err)
	assert.Equal(t, "ops", got["topic"], "a blank override keeps the channel value")

	got, err = ApplyOverrides("ntfy", base, nil)
	require.NoError(t, err)
	assert.Equal(t, base, got)

	// only the declared recipient fields may change: an override of the
	// server/api_base/proxy would point the channel's credentials elsewhere
	_, err = ApplyOverrides("ntfy", base, map[string]string{"server": "https://evil.example"})
	require.Error(t, err)
	_, err = ApplyOverrides("pagerduty", map[string]string{"routing_key": "r"}, map[string]string{"routing_key": "x"})
	require.Error(t, err, "types without a recipient field accept no overrides")
}

func TestValidateOverrides(t *testing.T) {
	require.NoError(t, ValidateOverrides("smtp", map[string]string{"to": "a@example.com"}))
	require.NoError(t, ValidateOverrides("smtp", nil))
	require.Error(t, ValidateOverrides("smtp", map[string]string{"host": "mx.example"}))
}
