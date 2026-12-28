package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOverviewAndFlowStatsEndpoints(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "ev1", Source: "nvr", Type: "probe", Severity: bellapi.SeverityCritical, Title: "down", DedupKey: "k", FiredAt: now,
	}))
	require.NoError(t, db.InsertRule(ctx, &rule.Rule{Name: "r1", Channels: []string{"c1"}, Enabled: true}))
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{
		ID: "n1", EventID: "ev1", RuleID: 1, Source: "nvr", Severity: "critical", Title: "down", CreatedAt: now,
	}))
	require.NoError(t, db.InsertIngestToken(ctx, &store.IngestToken{
		Name: "nvr", Token: "tok-123456", DefaultSource: "nvr",
	}))

	w, body := get(t, h, token, "/api/v1/overview?day_start_ms="+strconv.FormatInt(dayStart, 10))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, float64(1), body["notifications_total"])
	assert.Equal(t, float64(1), body["notifications_today"])
	assert.Equal(t, float64(1), body["notifications_unread"])
	assert.Equal(t, float64(1), body["notifications_critical_today"])
	assert.Equal(t, float64(1), body["ingest_tokens"])
	assert.Equal(t, float64(1), body["configured_sources"])
	assert.Equal(t, float64(1), body["rules"])

	w, _ = get(t, h, "", "/api/v1/overview")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w, body = get(t, h, token, "/api/v1/flow/stats")
	require.Equal(t, http.StatusOK, w.Code)
	srcs := body["sources"].(map[string]any)
	assert.Equal(t, float64(1), srcs["nvr"])
	rules := body["rules"].(map[string]any)
	assert.Equal(t, float64(1), rules["1"])
	edges := body["edges"].([]any)
	require.Len(t, edges, 1)
	assert.Equal(t, "nvr", edges[0].(map[string]any)["source"])
	assert.Equal(t, float64(1), edges[0].(map[string]any)["count"])
	assert.Equal(t, float64(0), body["pruned_sources"], "recent traffic: nothing to fold")

	// an explicit window_days=0 keeps everything; junk window_days is 400
	w, _ = get(t, h, token, "/api/v1/flow/stats?window_days=0")
	assert.Equal(t, http.StatusOK, w.Code)
	w, _ = get(t, h, token, "/api/v1/flow/stats?window_days=-3")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// non-GET is rejected
	req := httptest.NewRequest(http.MethodPost, "/api/v1/flow/stats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestMarkAllReadEndpointClearsAuthoritativeUnread(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	for _, id := range []string{"e1", "e2"} {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: id, Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: id, FiredAt: now,
		}))
	}
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{ID: "n1", EventID: "e1", Source: "nvr", Severity: "error", CreatedAt: now}))
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{ID: "n2", EventID: "e2", Source: "nvr", Severity: "error", CreatedAt: now}))
	require.NoError(t, db.MarkNotificationRead(ctx, "n1"))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/read-all", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var res map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, float64(1), res["count"])

	_, body := get(t, h, token, "/api/v1/overview")
	assert.Equal(t, float64(0), body["notifications_unread"])
}
