package rulepack

import (
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBundleRoundTripAndParse(t *testing.T) {
	in := []rule.Rule{{
		ID: 3, Name: "r1", Match: rule.Match{Source: "nvr", Tags: map[string]string{"zone": "lab"}},
		Channels: []string{"c1"}, CooldownSeconds: 120, DedupSeconds: 30,
		EscalateAfterSeconds: 600, EscalateTo: []string{"sms"}, PersistFilter: 2,
		NotifyResolved: true, Enabled: true, Priority: 50,
	}}
	b := BundleOf(in)
	assert.Equal(t, 1, b.Version)
	assert.NotEmpty(t, b.ExportedAt)
	require.Len(t, b.Rules, 1)
	out, err := Parse([]byte(`{"version":1,"rules":[{"name":"r1","match":{"source":"nvr","tags":{"zone":"lab"}},"channels":["c1"],"cooldown_seconds":120,"dedup_seconds":30,"escalate_after_seconds":600,"escalate_to":["sms"],"persist_filter":2,"notify_resolved":true,"enabled":true,"priority":50}]}`))
	require.NoError(t, err)
	require.Len(t, out, 1)
	got := out[0]
	assert.Equal(t, in[0].Name, got.Name)
	assert.Equal(t, in[0].Match.Source, got.Match.Source)
	assert.Equal(t, in[0].CooldownSeconds, got.CooldownSeconds)
	assert.Equal(t, in[0].EscalateTo, got.EscalateTo)
	assert.True(t, got.NotifyResolved)

	arr, err := Parse([]byte("- name: a\n  match: {source: s}\n  channels: [c]\n"))
	require.NoError(t, err)
	require.Len(t, arr, 1)
	assert.Equal(t, "a", arr[0].Name)

	raw, err := Parse([]byte(`[{"Name":"legacy","Match":{},"Channels":["c"]}]`))
	require.NoError(t, err)
	require.Len(t, raw, 1)
	assert.Equal(t, "legacy", raw[0].Name)

	empty, err := Parse([]byte("[]"))
	require.NoError(t, err)
	assert.Empty(t, empty)
	_, err = Parse([]byte("::bad: ["))
	assert.Error(t, err)
	_, err = Parse([]byte("foo: bar"))
	assert.Error(t, err)
}
