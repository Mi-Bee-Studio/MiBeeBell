package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuleExprValidationAPI(t *testing.T) {
	_, h, token := newTestAPI(t)

	w, body := doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"x","Channels":["c"],"Match":{"expr":"zone ="}}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	e := body["error"].(map[string]any)
	assert.Equal(t, "bad_expr", e["code"])
	assert.Equal(t, rule.ErrExpectValue, e["expr_code"])
	assert.InDelta(t, 6, e["pos"], 0)

	w, body = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"x","Channels":["c"],"Match":{"severity_gte":"warn"}}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "bad_match", body["error"].(map[string]any)["code"])

	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"lab","Channels":["c"],"Match":{"source":"mibee-nvr","expr":"zone in (lab, office)"}}`)
	require.Equal(t, http.StatusCreated, w.Code)

	w, body = get(t, h, token, "/api/v1/rules/1")
	require.Equal(t, http.StatusOK, w.Code)
	m := body["Match"].(map[string]any)
	assert.Equal(t, "zone in (lab, office)", m["expr"])
	assert.Equal(t, "1", m["tags"].(map[string]any)[rule.ExprGuardTag],
		"API output carries the compatibility guard (UI hides reserved keys)")

	w, _ = doJSON(t, h, http.MethodPut, "/api/v1/rules/1", token,
		`{"Name":"lab","Channels":["c"],"Enabled":true,"Match":{"expr":"(zone = lab"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "PUT validates too")

	// silences share the selector: same validation, expression accepted
	w, body = doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"match":{"expr":"severity >= nope"},"ends_at":9466848000000}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, rule.ErrBadSeverity, body["error"].(map[string]any)["expr_code"])

	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"match":{"source":"mibee-nvr","expr":"zone = lab"},"comment":"lab rework"}`)
	require.Equal(t, http.StatusCreated, w.Code)
}

func TestEventGetByID(t *testing.T) {
	db, h, token := newTestAPI(t)
	now := time.Now()
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: "ev-get-1", Source: "mibee-nvr", SourceRef: "cam-1", Type: "health.lost", Severity: "error",
		Title: "down", Tags: map[string]string{"zone": "lab"}, FiredAt: now, CreatedAt: now,
	}))

	w, body := get(t, h, token, "/api/v1/events/ev-get-1")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "health.lost", body["Type"])
	assert.Equal(t, "lab", body["Tags"].(map[string]any)["zone"])

	w, _ = get(t, h, token, "/api/v1/events/nope")
	assert.Equal(t, http.StatusNotFound, w.Code)

	w, _ = doJSON(t, h, http.MethodPut, "/api/v1/events/ev-get-1", token, "{}")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// previewFixture seeds two competing rules and five events:
//
//	team-nvr   prio 50   source = mibee-nvr AND zone = lab (structured tags)
//	catch-all  prio 200  expr: source in (mibee-nvr, mibee-steward)
//
//	e1 nvr/lab/error   e2 nvr/prod/warning   e3 steward/lab/critical
//	e4 nvr/lab resolved (skipped)            e5 other/lab/error (no rule)
func previewFixture(t *testing.T) (*store.DB, http.Handler, string, int64) {
	t.Helper()
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	team := &rule.Rule{Name: "team-nvr", Match: rule.Match{Source: "mibee-nvr", Tags: map[string]string{"zone": "lab"}},
		Channels: []string{"c"}, Enabled: true, Priority: 50}
	require.NoError(t, db.InsertRule(ctx, team))
	require.NoError(t, db.InsertRule(ctx, &rule.Rule{Name: "catch-all",
		Match: rule.Match{Expr: "source in (mibee-nvr, mibee-steward)"}, Channels: []string{"c"}, Enabled: true, Priority: 200}))

	base := time.Now().Add(-time.Hour)
	add := func(id, source, zone, sev string, i int, resolved bool) {
		at := base.Add(time.Duration(i) * time.Minute)
		ev := &bellapi.Event{ID: id, Source: source, Type: "t", Severity: sev, Title: id,
			Tags: map[string]string{"zone": zone}, DedupKey: id, FiredAt: at, CreatedAt: at}
		if resolved {
			ev.ResolvedAt = &at
		}
		require.NoError(t, db.InsertEvent(ctx, ev))
	}
	add("e1", "mibee-nvr", "lab", "error", 1, false)
	add("e2", "mibee-nvr", "prod", "warning", 2, false)
	add("e3", "mibee-steward", "lab", "critical", 3, false)
	add("e4", "mibee-nvr", "lab", "error", 4, true)
	add("e5", "other", "lab", "error", 5, false)
	return db, h, token, team.ID
}

func TestRulesPreviewRanked(t *testing.T) {
	_, h, token, _ := previewFixture(t)

	// new rule, prio 100: e1 stays with team-nvr (50), e3 is taken from catch-all, e5 was unrouted
	w, body := doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"expr":"zone = lab and severity >= error"},"priority":100}`)
	require.Equal(t, http.StatusOK, w.Code, "%v", body)
	assert.InDelta(t, 4, body["scanned"], 0, "resolve events are skipped")
	assert.InDelta(t, 3, body["matched"], 0)
	assert.Equal(t, true, body["ranked"])
	assert.InDelta(t, 2, body["wins"], 0)
	assert.InDelta(t, 1, body["unrouted"], 0)
	assert.InDelta(t, 1, body["shadowed"], 0)
	assert.Equal(t, []any{map[string]any{"rule": "catch-all", "count": float64(1)}}, body["taken_from"])
	assert.Equal(t, []any{map[string]any{"rule": "team-nvr", "count": float64(1)}}, body["shadowed_by"])
	assert.NotZero(t, body["since"])

	samples := body["samples"].([]any)
	require.Len(t, samples, 3)
	first := samples[0].(map[string]any)
	assert.Equal(t, "e5", first["id"], "newest first")
	assert.Equal(t, true, first["wins"])
	assert.Nil(t, first["current"], "unrouted today")

	// a priority tie goes to the existing rule (a new rule gets a higher id)
	w, body = doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"source":"mibee-nvr","expr":"zone = lab"},"priority":50}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.InDelta(t, 0, body["wins"], 0)
	assert.InDelta(t, 1, body["shadowed"], 0)
}

func TestRulesPreviewEditingExcludesSelf(t *testing.T) {
	_, h, token, teamID := previewFixture(t)
	// previewing team-nvr itself: without excluding it, it would shadow itself
	w, body := doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"source":"mibee-nvr","tags":{"zone":"lab"}},"priority":50,"rule_id":`+itoa(teamID)+`}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.InDelta(t, 1, body["matched"], 0)
	assert.InDelta(t, 1, body["wins"], 0)
	assert.Equal(t, []any{map[string]any{"rule": "catch-all", "count": float64(1)}}, body["taken_from"])
}

func TestRulesPreviewSelectorOnlyAndGuards(t *testing.T) {
	_, h, token, _ := previewFixture(t)

	w, body := doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"expr":"zone = lab"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, body["ranked"], "no priority = silence-style selector preview")
	assert.InDelta(t, 3, body["matched"], 0)
	assert.InDelta(t, 0, body["wins"], 0)

	w, body = doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"expr":"zone = lab"},"limit":1}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.InDelta(t, 1, body["scanned"], 0, "limit bounds the scan")

	w, body = doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token,
		`{"match":{"expr":"zone in ()"}}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, rule.ErrEmptyList, body["error"].(map[string]any)["expr_code"])

	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", token, `{bad`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w, _ = get(t, h, token, "/api/v1/rules/preview")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/rules/preview", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
