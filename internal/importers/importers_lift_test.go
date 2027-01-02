package importers

// 覆盖率补齐：helper 直测（severityGte/sanitize/str/intOf）、Alertmanager
// 去重与嵌套继承、match_re 精确锚点、优先级封顶、OnCall/Opsgenie 的
// 集成类型映射回退与无名字段回退、escalation 无目标告警。

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 小工具函数全分支直测。
func TestLiftSeverityGteSanitizeStrIntOf(t *testing.T) {
	assert.Equal(t, "error", severityGte("critical"))
	assert.Empty(t, severityGte("warning"))
	assert.Empty(t, severityGte("WARN"), "大小写不敏感")
	assert.Empty(t, severityGte("info"), "info 不抬级")
	assert.Equal(t, "bogus", severityGte("bogus"), "未知词原样透传")

	assert.Equal(t, "default", sanitize(""))
	assert.Equal(t, "default", sanitize("   "))
	assert.Equal(t, "ops-team-", sanitize("Ops Team!"), "非法字符映射为 -")
	assert.Equal(t, "abc-01", sanitize("ABC-01"))

	assert.Equal(t, "s", str("s"))
	assert.Equal(t, "42", str(json.Number("42")), "json.Number 分支")
	assert.Equal(t, "1.5", str(float64(1.5)), "float64 分支")
	assert.Empty(t, str(nil), "nil → 空串")
	assert.Empty(t, str(42), "int 不匹配返回空")

	assert.Equal(t, 2, intOf(float64(2.9)))
	assert.Equal(t, 7, intOf(7), "int 分支")
	assert.Equal(t, 5, intOf("5"), "字符串分支")
	assert.Zero(t, intOf("x"), "非数字字符串 → 0")
	assert.Zero(t, intOf(nil))
}

// Alertmanager：接收器去重/空名、嵌套路由继承父 receiver、match_re 精确锚点。
func TestLiftAlertmanagerBranches(t *testing.T) {
	cfg := []byte(`
route:
  receiver: root
  routes:
    - receiver: ops
      match_re:
        source: "^nvr$"
        alertname: "^BackupFailed$"
      routes:
        - match:
            team: infra
    - match_re:
        host: "^web$"
    - receiver: plain
receivers:
  - name: dup
  - name: dup
  - name: ""
`)
	rep, err := ParseAlertmanager(cfg)
	require.NoError(t, err)

	// 接收器去重：dup 只留一份，空名跳过 → 1 个占位通道
	require.Len(t, rep.Channels, 1)
	assert.Equal(t, "dup", rep.Channels[0].Name)

	require.Len(t, rep.Rules, 3)
	r0 := rep.Rules[0]
	assert.Equal(t, "nvr", r0.Match.Source, "match_re ^x$ 精确锚点 → source")
	assert.Equal(t, "BackupFailed", r0.Match.Type, "match_re ^x$ 精确锚点 → type")
	r1 := rep.Rules[1]
	assert.Equal(t, "ops", r1.Channels[0], "无 receiver 的子路由继承父级")
	assert.Equal(t, "infra", r1.Match.Tags["team"])
	r2 := rep.Rules[2]
	assert.Equal(t, "web", r2.Match.Tags["host"], "match_re 精确锚点默认分支建 tags")
}

// 全程无 match 的配置 → 提示告警（rep.Warnings）。
func TestLiftAlertmanagerNoMatchWarning(t *testing.T) {
	rep, err := ParseAlertmanager([]byte("route:\n  receiver: root\nreceivers:\n  - name: root\n"))
	require.NoError(t, err)
	assert.Empty(t, rep.Rules)
	found := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "no route with match") {
			found = true
		}
	}
	assert.True(t, found, "无 match 路由应产生提示")
}

// 深路由树把优先级顶到 200 封顶。
func TestLiftAlertmanagerPriorityCap(t *testing.T) {
	var b strings.Builder
	b.WriteString("route:\n  receiver: root\n  routes:\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&b, "    - receiver: r%d\n      match:\n        team: t%d\n", i, i)
	}
	b.WriteString("receivers:\n  - name: root\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&b, "  - name: r%d\n", i)
	}
	rep, err := ParseAlertmanager([]byte(b.String()))
	require.NoError(t, err)
	require.Len(t, rep.Rules, 105)
	assert.Equal(t, 200, rep.Rules[len(rep.Rules)-1].Priority, "优先级 200 封顶")
	assert.LessOrEqual(t, rep.Rules[0].Priority, 200)
}

// OnCall：集成类型映射的全部回退分支、无名字段回退、camelCase escalation。
func TestLiftOnCallBranches(t *testing.T) {
	oncall := []byte(`{
		"integrations":[
			{"name":"slack-parsed","type":"slack","url":"slack://A/B/C"},
			{"type":"slack"},
			{"type":"discord"},
			{"name":42,"type":"weird"},
			{"type":"telegram"},
			{"type":"dingtalk","url":"tok123"},
			{"type":"email"}
		],
		"escalationPolicies":[
			{"steps":[{"delay_minutes":7,"notify":"x"}]},
			{"name":"p2","steps":[{"after":"5","channel":"c1"}]}
		],
		"routes":[{"match":{"severity":"critical"},"channel":"ch"}],
		"junk":1
	}`)
	rep, err := ParseOnCall(oncall)
	require.NoError(t, err)

	chs := rep.Channels
	require.Len(t, chs, 7)
	assert.Equal(t, "slack_webhook", chs[0].Type, "slack URL 可解析 → 通道类型直取")
	assert.NotEmpty(t, chs[1].Config, "slack 无 URL → 占位配置")
	assert.Equal(t, "discord_webhook", chs[2].Type, "discord 无 URL → 占位")
	assert.Equal(t, "42", chs[3].Name, "数值名经 str(float64) 字符串化")
	assert.Equal(t, "webhook", chs[3].Type, "未知类型默认 webhook")
	assert.Equal(t, "replace-me", chs[4].Config["token"], "telegram 无 token → replace-me")
	assert.Equal(t, "dingtalk_robot", chs[5].Type)
	assert.Equal(t, "smtp", chs[6].Type, "email 无 URL → smtp 占位")

	require.Len(t, rep.Rules, 3)
	assert.Equal(t, "oncall-escalation-1", rep.Rules[0].Name, "无名 escalation 回退")
	assert.Equal(t, 420, rep.Rules[0].EscalateAfterSeconds, "delay_minutes 分钟→秒")
	assert.Equal(t, 300, rep.Rules[1].EscalateAfterSeconds, "字符串 after 也按分钟解析")
	assert.Equal(t, "oncall-route-1", rep.Rules[2].Name, "无名 route 回退")

	foundPlaceholder := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "placeholder webhook channel") {
			foundPlaceholder = true
		}
	}
	assert.True(t, foundPlaceholder, "webhook 空目标应提示补 URL")

	joined := ""
	for _, u := range rep.Unsupported {
		joined += u + ";"
	}
	assert.Contains(t, joined, "junk")
}

// Opsgenie：integrations 数组无名回退、webhook 占位提示、policies 键、
// 无名 policy/filter 回退、escalation 无目标告警。
func TestLiftOpsgenieBranches(t *testing.T) {
	og := []byte(`{
		"integrations":[{}, {"name":"og-i"}],
		"policies":[{"steps":[]}],
		"alertFilters":[{"conditions":{"severity":"critical"}}],
		"teams":[{"name":"sre"}]
	}`)
	rep, err := ParseOpsgenie(og)
	require.NoError(t, err)

	chs := rep.Channels
	require.Len(t, chs, 2)
	assert.Equal(t, "opsgenie-integration-1", chs[0].Name, "无名集成回退")
	assert.Equal(t, "webhook", chs[0].Type, "无类型集成默认 webhook")
	assert.Equal(t, "og-i", chs[1].Name)

	require.Len(t, rep.Rules, 2)
	assert.Equal(t, "opsgenie-policy-1", rep.Rules[0].Name, "无名 policy 回退")
	assert.Equal(t, "opsgenie-filter-1", rep.Rules[1].Name, "无名 filter 回退")
	assert.Equal(t, "error", rep.Rules[1].Match.SeverityGte, "filter severity 经 severityGte")

	foundNoTarget := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "no explicit channel targets") {
			foundNoTarget = true
		}
	}
	assert.True(t, foundNoTarget, "escalation 无目标应告警")

	joined := ""
	for _, u := range rep.Unsupported {
		joined += u + ";"
	}
	assert.Contains(t, joined, "teams", "teams 记入未导入清单")
}
