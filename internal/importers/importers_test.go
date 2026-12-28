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

func TestImporterCoverageBranches(t *testing.T) {
	assert.Equal(t, "channels", Detect([]byte("ntfy://h/t")))
	assert.Equal(t, "rules", Detect([]byte(`{"rules":[]}`)))
	assert.Equal(t, "opsgenie", Detect([]byte(`{"escalationPolicies":[]}`)))
	assert.Equal(t, "oncall", Detect([]byte(`{"escalation_chains":[]}`)))
	assert.Equal(t, "channels", Detect([]byte(`{"urls":["x"]}`)))
	assert.Equal(t, "unknown", Detect([]byte("hello")))

	// JSON channels variants
	rep, err := ParseChannelURLs([]byte(`{"urls":["ntfy://h/t"],"items":[{"url":"bell://webhook?url=http%3A%2F%2Fx","name":"hook"}]}`))
	require.NoError(t, err)
	assert.Len(t, rep.Channels, 2)
	rep, err = ParseChannelURLs([]byte(`["webhook://h/x",{"url":"bell://webhook?url=http%3A%2F%2Fy","name":"n"}]`))
	require.NoError(t, err)
	assert.Len(t, rep.Channels, 2)
	rep, err = ParseChannelURLs([]byte("  "))
	require.NoError(t, err)
	assert.Empty(t, rep.Channels)
	_, err = ParseChannelURLs([]byte("{bad"))
	assert.Error(t, err)
	_, err = ParseChannelURLs([]byte("[bad"))
	assert.Error(t, err)

	// rules via rulepack
	rep, err = Parse([]byte(`{"version":1,"rules":[{"name":"r1","match":{"source":"s"},"channels":["c"]}]}`), "rules")
	require.NoError(t, err)
	require.Len(t, rep.Rules, 1)
	rep, err = ParseRules([]byte("[]"))
	require.NoError(t, err)
	assert.NotEmpty(t, rep.Unsupported)
	_, err = ParseRules([]byte("::bad: ["))
	assert.Error(t, err)
	_, err = Parse([]byte("x"), "nope")
	assert.Error(t, err)

	// alertmanager edge cases
	rep, err = ParseAlertmanager([]byte("receivers: []\n"))
	require.NoError(t, err)
	assert.NotEmpty(t, rep.Unsupported)
	_, err = ParseAlertmanager([]byte("::bad: ["))
	assert.Error(t, err)
	am := []byte(`
global:
  smtp:
    smarthost: smtp.example:25
    from: a@b
route:
  receiver: default
  routes:
    - receiver: ops
      match_re:
        host: "^(web|db)$"
receivers:
  - name: ops
`)
	rep, err = ParseAlertmanager(am)
	require.NoError(t, err)
	assert.NotEmpty(t, rep.Warnings)
	joined := ""
	for _, u := range rep.Unsupported {
		joined += u
	}
	assert.Contains(t, joined, "match_re")

	// oncall variants
	_, err = ParseOnCall([]byte("{bad"))
	assert.Error(t, err)
	oncall := []byte(`{"integrations":[{"name":"i","type":"discord","url":"https://discord.com/api/webhooks/1/2"},{"type":"telegram","bot_token":"t"},{"type":"feishu","webhook_url":"https://open.feishu.cn/open-apis/bot/v2/hook/x"},{"type":"wechat","url":"k"},{"type":"ding","url":"t"},{"type":"email","url":"smtp://u:p@h?from=a@b&to=c@d"}],"escalation_policies":[{"name":"p","steps":[{"delay":2,"notify_to_users_queue":["u1"],"after":3}]}],"routes":[{"name":"r","match":{"zone":"lab"},"channel":"i"},{"name":"badroute"}],"extra":1}`)
	rep, err = ParseOnCall(oncall)
	require.NoError(t, err)
	assert.NotEmpty(t, rep.Channels)
	assert.NotEmpty(t, rep.Rules)
	assert.NotEmpty(t, rep.Unsupported)

	// opsgenie variants
	_, err = ParseOpsgenie([]byte("{bad"))
	assert.Error(t, err)
	og := []byte(`{"integrations":{"slack-main":{},"webhook-x":{}},"escalation_policies":[{"name":"p","rules":[{"delayMinutes":4,"channel":"slack-main"}]}],"alertFilters":[{"name":"f","conditions":{"team":"sre"}}],"teams":[{"name":"sre"}],"other":1}`)
	rep, err = ParseOpsgenie(og)
	require.NoError(t, err)
	assert.Len(t, rep.Channels, 2)
	assert.NotEmpty(t, rep.Rules)
	_, err = Parse([]byte("x"), "oncall")
	assert.Error(t, err)
}
