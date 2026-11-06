package rule

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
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

func TestMatchExpr(t *testing.T) {
	ev := &bellapi.Event{
		Source: "mibee-nvr", Type: "health.lost", Severity: bellapi.SeverityError,
		Tags: map[string]string{"zone": "front-door", "camera_name": "前院"},
	}
	cases := []struct {
		name string
		m    Match
		want bool
	}{
		{"expr hit", Match{Expr: "zone = front-door"}, true},
		{"expr miss", Match{Expr: "zone = backyard"}, false},
		{"expr ANDs with fields", Match{Source: "mibee-nvr", Expr: "zone = backyard"}, false},
		{"fields AND with expr", Match{Source: "prometheus", Expr: "zone = front-door"}, false},
		{"blank expr is absent", Match{Expr: "   "}, true},
		{"broken expr fails closed", Match{Expr: "zone = (("}, false},
		{"or across tag values", Match{Expr: "zone in (backyard, front-door) and severity >= error"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.m.Matches(ev))
		})
	}
}

func TestMatchValidate(t *testing.T) {
	assert.NoError(t, Match{}.Validate())
	assert.NoError(t, Match{SeverityGte: "warning", Expr: "zone = lab"}.Validate())
	assert.NoError(t, Match{Expr: "  "}.Validate(), "blank expression = no condition")

	err := Match{Expr: "zone ="}.Validate()
	var xe *ExprError
	require.True(t, errors.As(err, &xe))
	assert.Equal(t, ErrExpectValue, xe.Code)

	err = Match{SeverityGte: "warn"}.Validate()
	require.Error(t, err)
	assert.False(t, errors.As(err, &xe), "severity_gte is not an expression error")
}

func TestCompileCached(t *testing.T) {
	for i := 0; i < exprCacheMax+10; i++ {
		_, err := compileCached(fmt.Sprintf("n = %d", i))
		require.NoError(t, err)
	}
	exprCache.RLock()
	n := len(exprCache.m)
	exprCache.RUnlock()
	assert.LessOrEqual(t, n, exprCacheMax)

	x1, err1 := compileCached("a = ((")
	x2, err2 := compileCached("a = ((")
	assert.Nil(t, x1)
	assert.Nil(t, x2)
	assert.Same(t, err1, err2, "compile failures are cached too")
}

func TestPickWithExpr(t *testing.T) {
	// multi-team routing: lab traffic of either team goes to the lab rule;
	// everything else falls through to the per-team default.
	rules := []Rule{
		{ID: 1, Name: "lab", Match: Match{Expr: "zone = lab and source in (mibee-nvr, mibee-steward)"}, Enabled: true, Priority: 50},
		{ID: 2, Name: "nvr-default", Match: Match{Source: "mibee-nvr"}, Enabled: true, Priority: 100},
	}
	lab := &bellapi.Event{Source: "mibee-nvr", Type: "x", Severity: "error", Tags: map[string]string{"zone": "lab"}}
	prod := &bellapi.Event{Source: "mibee-nvr", Type: "x", Severity: "error", Tags: map[string]string{"zone": "prod"}}
	require.NotNil(t, Pick(rules, lab))
	assert.Equal(t, "lab", Pick(rules, lab).Name)
	require.NotNil(t, Pick(rules, prod))
	assert.Equal(t, "nvr-default", Pick(rules, prod).Name)
}

func TestMatchSerialization(t *testing.T) {
	var j Match
	require.NoError(t, json.Unmarshal([]byte(`{"source":"a","severity_gte":"error","expr":"zone = lab"}`), &j))
	assert.Equal(t, Match{Source: "a", SeverityGte: "error", Expr: "zone = lab"}, j)
	out, err := json.Marshal(Match{Source: "a"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"source":"a"}`, string(out), "omitempty keeps legacy rows byte-identical")

	var y Match
	require.NoError(t, yaml.Unmarshal([]byte("source: a\nseverity_gte: warning\nexpr: zone = lab\n"), &y))
	assert.Equal(t, Match{Source: "a", SeverityGte: "warning", Expr: "zone = lab"}, y,
		"config seeds use the documented snake_case keys")
}

// legacyMatch is the Match shape of builds that predate Match.Expr.
type legacyMatch struct {
	Source      string            `json:"source,omitempty"`
	Type        string            `json:"type,omitempty"`
	SeverityGte string            `json:"severity_gte,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
}

func TestMatchExprGuard(t *testing.T) {
	m := Match{Source: "s", Tags: map[string]string{"zone": "lab"}, Expr: "a = b"}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(b, &raw))
	assert.Equal(t, "1", raw["tags"].(map[string]any)[ExprGuardTag], "serialized form carries the guard")
	assert.NotContains(t, m.Tags, ExprGuardTag, "marshal must not mutate the caller's map")

	var back Match
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, m, back, "current builds strip the guard again")

	b, err = json.Marshal(Match{Expr: "a = b"})
	require.NoError(t, err)
	var exprOnly Match
	require.NoError(t, json.Unmarshal(b, &exprOnly))
	assert.Equal(t, Match{Expr: "a = b"}, exprOnly, "guard-only tag set decodes back to nil tags")

	// an older build drops expr but enforces the guard tag → matches nothing
	var old legacyMatch
	require.NoError(t, json.Unmarshal(b, &old))
	legacy := Match{Source: old.Source, Type: old.Type, SeverityGte: old.SeverityGte, Tags: old.Tags}
	assert.False(t, legacy.Matches(&bellapi.Event{Source: "x", Severity: "critical"}),
		"older peers fail closed instead of turning an expression silence global")

	// the older build re-serializes without expr; back on a current build the
	// guard survives (its expression is gone), so the selector stays closed
	ob, err := json.Marshal(old)
	require.NoError(t, err)
	var again Match
	require.NoError(t, json.Unmarshal(ob, &again))
	assert.Equal(t, "1", again.Tags[ExprGuardTag])
	assert.False(t, again.Matches(&bellapi.Event{Source: "x", Severity: "critical"}))
}
