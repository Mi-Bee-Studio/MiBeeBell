package rule

import (
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchSelectors(t *testing.T) {
	ev := &bellapi.Event{
		Source: "mibee-nvr", Type: "health.lost", Severity: bellapi.SeverityError,
		Tags: map[string]string{"zone": "front-door", "camera_name": "前院"},
	}

	cases := []struct {
		name string
		m    Match
		want bool
	}{
		{"empty matches all", Match{}, true},
		{"source hit", Match{Source: "mibee-nvr"}, true},
		{"source miss", Match{Source: "prometheus"}, false},
		{"type hit", Match{Type: "health.lost"}, true},
		{"type miss", Match{Type: "health.freeze"}, false},
		{"severity gte equal", Match{SeverityGte: "error"}, true},
		{"severity gte above", Match{SeverityGte: "critical"}, false},
		{"severity gte below", Match{SeverityGte: "info"}, true},
		{"tags subset hit", Match{Tags: map[string]string{"zone": "front-door"}}, true},
		{"tags value miss", Match{Tags: map[string]string{"zone": "backyard"}}, false},
		{"tags missing key", Match{Tags: map[string]string{"floor": "1"}}, false},
		{"combined", Match{Source: "mibee-nvr", SeverityGte: "warning", Tags: map[string]string{"zone": "front-door"}}, true},
		{"combined miss", Match{Source: "mibee-nvr", SeverityGte: "critical", Tags: map[string]string{"zone": "front-door"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.m.Matches(ev))
		})
	}
}

func TestPickPriorityResolution(t *testing.T) {
	rules := []Rule{
		{ID: 3, Name: "generic", Match: Match{Source: "mibee-nvr"}, Enabled: true, Priority: 100},
		{ID: 7, Name: "offline", Match: Match{Type: "health.lost"}, Enabled: true, Priority: 10},
		{ID: 9, Name: "disabled", Match: Match{Type: "health.lost"}, Enabled: false, Priority: 1},
	}
	ev := &bellapi.Event{Source: "mibee-nvr", Type: "health.lost", Severity: bellapi.SeverityError}

	got := Pick(rules, ev)
	require.NotNil(t, got)
	assert.Equal(t, "offline", got.Name, "lowest priority value wins")

	tie := []Rule{
		{ID: 12, Name: "later", Match: Match{Source: "mibee-nvr"}, Enabled: true, Priority: 10},
		{ID: 5, Name: "earlier", Match: Match{Source: "mibee-nvr"}, Enabled: true, Priority: 10},
	}
	got = Pick(tie, ev)
	require.NotNil(t, got)
	assert.Equal(t, "earlier", got.Name, "priority tie breaks by lower id")
}

func TestPickNoMatch(t *testing.T) {
	rules := []Rule{{ID: 1, Name: "x", Match: Match{Source: "prometheus"}, Enabled: true}}
	ev := &bellapi.Event{Source: "mibee-nvr", Type: "t", Severity: bellapi.SeverityInfo}
	assert.Nil(t, Pick(rules, ev))
}
