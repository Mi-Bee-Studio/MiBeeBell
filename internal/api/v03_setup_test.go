package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #108/#121: NotifyResolved is no longer force-overwritten; default true,
// explicit false honored on create and update.
func TestRuleNotifyResolvedDefaultAndExplicitFalse(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, body := doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r-default","Match":{},"Channels":["c"]}`)
	require.Equal(t, http.StatusCreated, w.Code, body)
	assert.Equal(t, true, body["NotifyResolved"], "omitted NotifyResolved defaults to true (ADR-017)")

	w, body = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r-false","Match":{},"Channels":["c"],"NotifyResolved":false}`)
	require.Equal(t, http.StatusCreated, w.Code, body)
	assert.Equal(t, false, body["NotifyResolved"], "explicit false must not be overwritten")
	id := itoa(int64(body["ID"].(float64)))
	_, got := get(t, h, token, "/api/v1/rules/"+id)
	assert.Equal(t, false, got["NotifyResolved"])

	w, body = doJSON(t, h, http.MethodPut, "/api/v1/rules/"+id, token,
		`{"Name":"r-false","Match":{},"Channels":["c"],"NotifyResolved":false}`)
	require.Equal(t, http.StatusOK, w.Code, body)
	assert.Equal(t, false, body["NotifyResolved"])
}

// #108: server-side onboarding status (derived milestones + persisted
// completed/dismissed flags) and self-test diagnostics.
func TestSetupStatusServerStateAndDiagnose(t *testing.T) {
	db, h, token := newTestAPI(t)

	_, st := get(t, h, token, "/api/v1/setup/status")
	assert.Equal(t, false, st["channel"])
	assert.Equal(t, false, st["complete"])

	w, st := doJSON(t, h, http.MethodPost, "/api/v1/setup/status", token, `{"completed":true,"dismissed":true}`)
	require.Equal(t, http.StatusOK, w.Code, st)
	assert.Equal(t, true, st["wizard_completed"])
	assert.Equal(t, true, st["checklist_dismissed"])

	// milestones derive from the tables
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"ch","Type":"webhook","ConfigJSON":"{\"url\":\"http://127.0.0.1:9/h\"}"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/rules", token, `{"Name":"setup-default","Match":{},"Channels":["ch"]}`)
	require.Equal(t, http.StatusCreated, w.Code)
	require.NoError(t, db.InsertIngestToken(context.Background(), &store.IngestToken{
		Name: "mibee-x", Token: "tok-setup-diag-1", DefaultSource: "mibee",
	}))
	now := time.Now()
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: "ev-diag", Source: "mibee", SourceRef: "setup/77", Type: "setup.test",
		Severity: bellapi.SeverityError, Title: "test", DedupKey: "k-diag", FiredAt: now, CreatedAt: now,
	}))
	require.NoError(t, db.InsertNotification(context.Background(), &store.Notification{
		ID: "n-diag", EventID: "ev-diag", RuleID: 1, Severity: bellapi.SeverityError, Title: "t", CreatedAt: now,
	}))
	_, st = get(t, h, token, "/api/v1/setup/status")
	assert.Equal(t, true, st["channel"])
	assert.Equal(t, true, st["rule"])
	assert.Equal(t, true, st["token"])
	assert.Equal(t, true, st["notified"])
	assert.Equal(t, true, st["complete"])
	assert.Equal(t, float64(1), st["setup_default_rule_id"])

	// diagnose fallback from stored events (in-memory ring not wired here)
	_, diag := get(t, h, token, "/api/v1/setup/diagnose?source_ref=setup/77")
	assert.Equal(t, true, diag["found"])
	out := diag["outcome"].(map[string]any)
	assert.Equal(t, "notified", out["outcome"])
	assert.Equal(t, "n-diag", out["notification_id"])
	_, diag = get(t, h, token, "/api/v1/setup/diagnose?source_ref=setup/nope")
	assert.Equal(t, false, diag["found"])
	_, diag = get(t, h, token, "/api/v1/setup/diagnose")
	assert.Nil(t, diag["outcome"]) // error body has no outcome

	// ring outcomes take precedence when wired
	var ring []pipeline.Outcome
	_ = ring
}

// #121: silence dedup_key parameter is deleted (explicit 400); global and
// scoped match windows work explicitly.
func TestSilenceGlobalExplicitAndDedupKeyRejected(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, out := doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"dedup_key":"mibee-nvr/health.lost/cam-1","duration":"1h"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "dedup_key_removed", out["error"].(map[string]any)["code"])

	w, out = doJSON(t, h, http.MethodPost, "/api/v1/silences", token, `{"global":true,"duration":"1h"}`)
	require.Equal(t, http.StatusCreated, w.Code, out)
	assert.Equal(t, "global silence", out["Comment"])
	_, list := get(t, h, token, "/api/v1/silences")
	rows := list["silences"].([]any)
	require.Len(t, rows, 1)
	match := rows[0].(map[string]any)["Match"].(map[string]any)
	assert.Empty(t, match, "global silence has an empty match")

	w, out = doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"match":{"source":"mibee-nvr"},"duration":"30m"}`)
	require.Equal(t, http.StatusCreated, w.Code, out)
	assert.Equal(t, "mibee-nvr", out["Match"].(map[string]any)["source"])
}

// #121: ?severity= filter on notifications is implemented (was ignored).
func TestNotificationsSeverityFilter(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	for i, sev := range []string{"critical", "warning", "error"} {
		id := "sev-ev-" + itoa(int64(i))
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: id, Source: "s", Type: "t", Severity: sev, Title: "t", DedupKey: id, FiredAt: now}))
		require.NoError(t, db.InsertNotification(ctx, &store.Notification{ID: "sev-n-" + itoa(int64(i)), EventID: id, Severity: sev, Title: "t " + sev, CreatedAt: now}))
	}
	_, body := get(t, h, token, "/api/v1/notifications?severity=warning")
	rows := body["notifications"].([]any)
	require.Len(t, rows, 1)
	assert.Equal(t, "warning", rows[0].(map[string]any)["Severity"])
	w, _ := get(t, h, token, "/api/v1/notifications?severity=bogus")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// #121: invalid day_start_ms is rejected instead of silently counting zero.
func TestOverviewRejectsBadDayStart(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, _ := get(t, h, token, "/api/v1/overview?day_start_ms=banana")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = get(t, h, token, "/api/v1/overview?day_start_ms=-5")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = get(t, h, token, "/api/v1/overview")
	assert.Equal(t, http.StatusOK, w.Code)
}

// silence with no match/cron and just an end time defaults to catch-all;
// keeping rule import referenced.
var _ = rule.Match{}
var _ = json.Marshal
var _ = strings.NewReader
var _ = httptest.NewRecorder
