package rule

import (
	"errors"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exprEvent is the fixture every evaluation case runs against.
func exprEvent() *bellapi.Event {
	return &bellapi.Event{
		Source: "mibee-nvr", SourceRef: "cam-12", Type: "health.lost",
		Severity: bellapi.SeverityWarning, Title: "Camera offline", Body: "disk full on nas-a",
		Tags: map[string]string{
			"zone": "lab", "camera_name": "前院", "disk_pct": "93.5",
			"k8s.io/ns": "infra", "and": "kw-tag",
		},
	}
}

func TestExprEval(t *testing.T) {
	cases := []struct {
		expr string
		want bool
	}{
		// equality on reserved fields (names are case-insensitive)
		{`source = mibee-nvr`, true},
		{`source == "mibee-nvr"`, true},
		{`Source = mibee-nvr`, true},
		{`source != mibee-nvr`, false},
		{`type = health.lost`, true},
		{`source_ref = cam-12`, true},
		{`ref = cam-12`, true},
		{`title = 'Camera offline'`, true},
		// bare identifiers and tags.<key> address tags
		{`zone = lab`, true},
		{`tags.zone = lab`, true},
		{`zone = office`, false},
		{`camera_name = 前院`, true},
		{`k8s.io/ns = infra`, true},
		{`tags.and = kw-tag`, true}, // reserved word as a tag key via tags.<key>
		// a missing tag reads as the empty string (Alertmanager semantics)
		{`floor = ""`, true},
		{`floor != ""`, false},
		{`zone != ""`, true},
		{`floor != 1`, true},
		// regex: fully anchored, RE2
		{`type =~ health.*`, true},
		{`type =~ "health"`, false}, // anchored: no substring hit
		{`body =~ ".*nas-(a|b).*"`, true},
		{`type !~ "motion\..*"`, true},
		{`title =~ "(?i)camera.*"`, true},
		// severity compares by rank
		{`severity >= warning`, true},
		{`severity > warning`, false},
		{`severity < error`, true},
		{`severity <= info`, false},
		{`severity = warning`, true},
		{`severity in (error, critical)`, false},
		{`severity not in (error, critical)`, true},
		// numeric comparison on other fields
		{`disk_pct > 90`, true},
		{`disk_pct >= 93.5`, true},
		{`disk_pct < 50`, false},
		{`zone > 1`, false}, // non-numeric event value never compares
		{`floor < 1`, false},
		// set membership
		{`zone in (lab, office)`, true},
		{`zone in ("office", 'home')`, false},
		{`zone not in (office)`, true},
		{`source in (mibee-nvr)`, true},
		// boolean structure and precedence (not > and > or)
		{`zone = lab and severity >= warning`, true},
		{`zone = lab && severity >= error`, false},
		{`zone = office or severity >= warning`, true},
		{`zone = office || type = x`, false},
		{`not zone = office`, true},
		{`!(zone = lab)`, false},
		{`NOT zone = lab`, false},
		{`zone = office or zone = lab and severity >= error`, false},    // and binds tighter
		{`(zone = office or zone = lab) and severity >= warning`, true}, // parens override
		{`zone = lab AND (type = x OR source = mibee-nvr)`, true},
		{`not not zone = lab`, true},
		// quoting and escapes
		{`title = "Camera \"x\""`, false},
		{`body =~ "disk\s+full.*"`, true}, // unknown escapes pass through (regex friendly)
		{`zone = 'la\'b'`, false},
	}
	ev := exprEvent()
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			x, err := Compile(tc.expr)
			require.NoError(t, err)
			assert.Equal(t, tc.want, x.Eval(ev))
		})
	}
}

func TestExprQuotedEscapes(t *testing.T) {
	ev := &bellapi.Event{Title: `say "hi"`, Tags: map[string]string{"p": `a\b`, "q": "it's"}}
	for _, src := range []string{`title = "say \"hi\""`, `p = "a\\b"`, `q = 'it\'s'`, `q = "it's"`} {
		x, err := Compile(src)
		require.NoError(t, err, src)
		assert.True(t, x.Eval(ev), src)
	}
}

func TestExprNilTagsAndUnknownSeverity(t *testing.T) {
	ev := &bellapi.Event{Source: "s", Severity: "weird"}
	x, err := Compile(`zone != lab and severity < info`)
	require.NoError(t, err)
	assert.True(t, x.Eval(ev), "nil tags read as empty; unknown severity ranks below info")
}

func TestExprCompileErrors(t *testing.T) {
	cases := []struct {
		expr string
		code string
		pos  int // 0-based rune offset
	}{
		{`zone`, ErrExpectOp, 4},
		{`zone lab`, ErrExpectOp, 5},
		{`zone =`, ErrExpectValue, 6},
		{`= lab`, ErrUnexpected, 0},
		{`zone = lab and`, ErrUnexpected, 14},
		{`zone = lab zone = x`, ErrUnexpected, 11},
		{`(zone = lab`, ErrUnclosed, 0},
		{`zone = lab)`, ErrUnexpected, 10},
		{`()`, ErrUnexpected, 1},
		{`zone = "lab`, ErrUnterminated, 7},
		{`severity >= warn`, ErrBadSeverity, 12},
		{`severity in (error, fatal)`, ErrBadSeverity, 20},
		{`type =~ "health(("`, ErrBadRegex, 8},
		{`disk_pct > lots`, ErrBadNumber, 11},
		{`zone in ()`, ErrEmptyList, 8},
		{`zone in (a b)`, ErrUnexpected, 11},
		{`zone in lab`, ErrUnexpected, 8},
		{`zone not lab`, ErrUnexpected, 9},
		{`zone = and`, ErrExpectValue, 7}, // reserved word must be quoted as a value
		{`zone = lab ; x`, ErrUnexpected, 11},
		{`前院 = 1 and ~`, ErrUnexpected, 11}, // positions count runes, not bytes
	}
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			_, err := Compile(tc.expr)
			require.Error(t, err)
			var xe *ExprError
			require.True(t, errors.As(err, &xe), "want *ExprError, got %T", err)
			assert.Equal(t, tc.code, xe.Code)
			assert.Equal(t, tc.pos, xe.Pos)
			assert.Contains(t, err.Error(), tc.code)
		})
	}
}

func TestExprLimits(t *testing.T) {
	_, err := Compile(strings.Repeat("(", maxExprDepth+1) + "a = b" + strings.Repeat(")", maxExprDepth+1))
	var xe *ExprError
	require.True(t, errors.As(err, &xe))
	assert.Equal(t, ErrTooDeep, xe.Code)

	_, err = Compile(strings.Repeat("(", maxExprDepth) + "a = b" + strings.Repeat(")", maxExprDepth))
	assert.NoError(t, err, "exactly at the depth cap is fine")

	_, err = Compile("a = " + strings.Repeat("x", maxExprLen))
	require.True(t, errors.As(err, &xe))
	assert.Equal(t, ErrTooLong, xe.Code)

	_, err = Compile(strings.Repeat("!", maxExprDepth+1) + "a = b")
	require.True(t, errors.As(err, &xe), "negation chains are depth-capped too")
	assert.Equal(t, ErrTooDeep, xe.Code)
}

func TestExprEmptyAndString(t *testing.T) {
	_, err := Compile("   ")
	var xe *ExprError
	require.True(t, errors.As(err, &xe), "blank expression is an error at Compile; Match treats blank as absent")
	assert.Equal(t, ErrUnexpected, xe.Code)

	x, err := Compile(" zone = lab ")
	require.NoError(t, err)
	assert.Equal(t, " zone = lab ", x.String())
}
