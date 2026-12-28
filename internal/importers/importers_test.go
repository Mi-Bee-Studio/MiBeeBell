package importers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseChannelURLList(t *testing.T) {
	lines := []byte("discord://id/tok\nntfy://n.example/ops\ngotify://h/tok\n# comment\n")
	rep, err := Parse(lines, "auto")
	require.NoError(t, err)
	assert.Equal(t, "channels", rep.Format)
	require.Len(t, rep.Channels, 2)
	assert.Equal(t, "discord_webhook", rep.Channels[0].Type)
	assert.Len(t, rep.Unsupported, 1)
	assert.Contains(t, rep.Unsupported[0], "gotify")

	jsonList := []byte(`{"urls":["slack://A/B/C","bogus://x"]}`)
	rep, err = Parse(jsonList, "")
	require.NoError(t, err)
	require.Len(t, rep.Channels, 1)
	assert.Equal(t, "slack_webhook", rep.Channels[0].Type)
	assert.Len(t, rep.Unsupported, 1)
	rep, err = Parse([]byte(`[{"url":"pagerduty://rk","name":"pd"}]`), "channels")
	require.NoError(t, err)
	assert.Equal(t, "pd", rep.Channels[0].Name)
}

func TestParseAlertmanagerRoutes(t *testing.T) {
	cfg := []byte(`
route:
  receiver: default
  group_by: [alertname]
  routes:
    - receiver: ops
      match:
        severity: critical
        job: nvr
        team: infra
      match_re:
        host: "^web$"
    - receiver: archive
      match:
        alertname: BackupFailed
      continue: true
receivers:
  - name: default
  - name: ops
  - name: archive
inhibit_rules:
  - source_match: {severity: critical}
    target_match: {severity: warning}
`)
	rep, err := Parse(cfg, "auto")
	require.NoError(t, err)
	assert.Equal(t, "alertmanager", rep.Format)
	assert.Len(t, rep.Channels, 3, "receivers become placeholder webhook channels")
	require.Len(t, rep.Rules, 2)
	assert.Equal(t, "ops", rep.Rules[0].Channels[0])
	assert.Equal(t, "nvr", rep.Rules[0].Match.Source)
	assert.Equal(t, "error", rep.Rules[0].Match.SeverityGte)
	assert.Equal(t, "infra", rep.Rules[0].Match.Tags["team"])
	assert.Equal(t, "web", rep.Rules[0].Match.Tags["host"])
	// unsupported list mentions inhibit_rules and group_by/continue
	joined := ""
	for _, u := range rep.Unsupported {
		joined += u + "\n"
	}
	assert.Contains(t, joined, "inhibit_rules")
	assert.Contains(t, joined, "group_by")
	assert.Contains(t, joined, "continue")
}

func TestParseOnCallAndOpsgenie(t *testing.T) {
	oncall := []byte(`{
		"integrations":[{"name":"slack-ops","type":"slack","url":"https://hooks.slack.com/services/A/B/C"}],
		"escalation_chains":[{"name":"primary","steps":[{"after":10,"notify":"slack-ops"}]}],
		"routes":[{"name":"critical","match":{"severity":"critical"},"channel":"slack-ops"}],
		"extra_field":1
	}`)
	rep, err := Parse(oncall, "auto")
	require.NoError(t, err)
	assert.Equal(t, "oncall", rep.Format)
	require.Len(t, rep.Channels, 1)
	assert.Equal(t, "slack_webhook", rep.Channels[0].Type)
	require.Len(t, rep.Rules, 2)
	assert.Equal(t, 600, rep.Rules[0].EscalateAfterSeconds)
	assert.Contains(t, rep.Unsupported[0], "extra_field")

	og := []byte(`{
		"integrations":[{"name":"tg","type":"telegram","bot_token":"tok123"}],
		"escalationPolicies":[{"name":"p1","steps":[{"delayMinutes":5,"notify":"tg"}]}],
		"teams":[{"name":"sre"}]
	}`)
	rep, err = Parse(og, "auto")
	require.NoError(t, err)
	assert.Equal(t, "opsgenie", rep.Format)
	require.Len(t, rep.Channels, 1)
	assert.Equal(t, "telegram", rep.Channels[0].Type)
	require.Len(t, rep.Rules, 1)
	assert.Equal(t, 300, rep.Rules[0].EscalateAfterSeconds)
	foundTeams := false
	for _, u := range rep.Unsupported {
		if u != "" {
			foundTeams = true
		}
	}
	assert.True(t, foundTeams)
}

func TestParseRulesAndUnknown(t *testing.T) {
	rep, err := Parse([]byte(`{"rules":[{"Name":"r1","Match":{"source":"s"},"Channels":["c"]}]}`), "auto")
	require.NoError(t, err)
	require.Len(t, rep.Rules, 1)
	_, err = Parse([]byte("unknown content"), "auto")
	assert.Error(t, err)
	_, err = Parse([]byte("x"), "nope")
	assert.Error(t, err)
}
