package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOverviewCountsFullRetainedTables(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	// Fixed midday local time so the day boundary cannot flake at midnight.
	dayStart := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	now := dayStart.Add(12 * time.Hour)

	// 3 tokens, but only 2 distinct default sources (one empty → "custom").
	require.NoError(t, db.InsertIngestToken(ctx, &IngestToken{Name: "a", Token: "tok-aaaa", DefaultSource: "nvr"}))
	require.NoError(t, db.InsertIngestToken(ctx, &IngestToken{Name: "b", Token: "tok-bbbb", DefaultSource: "nvr"}))
	require.NoError(t, db.InsertIngestToken(ctx, &IngestToken{Name: "c", Token: "tok-cccc", DefaultSource: ""}))
	require.NoError(t, db.InsertRule(ctx, &rule.Rule{Name: "r1", Channels: []string{"ch1"}, Enabled: true}))
	require.NoError(t, db.InsertChannel(ctx, &Channel{Name: "ch1", Type: "webhook", ConfigJSON: `{}`, Enabled: true}))

	// Notifications spanning yesterday/today, read/unread, critical/resolved,
	// and more than a 2-row browser window so window-limited counting fails.
	for _, id := range []string{"e1", "e2", "e3", "e4"} {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: id, Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: id, FiredAt: now}))
	}
	for _, n := range []Notification{
		{ID: "n1", EventID: "e1", RuleID: 1, Source: "nvr", Severity: "critical", CreatedAt: now.Add(-30 * time.Minute)},
		{ID: "n2", EventID: "e2", RuleID: 1, Source: "custom", Severity: "critical", Resolved: true, CreatedAt: now.Add(-20 * time.Minute)},
		{ID: "n3", EventID: "e3", RuleID: 1, Source: "unconfigured", Severity: "warning", CreatedAt: now.Add(-10 * time.Minute)},
		{ID: "n4", EventID: "e4", RuleID: 1, Source: "nvr", Severity: "error", CreatedAt: now.Add(-48 * time.Hour)},
	} {
		require.NoError(t, db.InsertNotification(ctx, &n))
	}
	require.NoError(t, db.MarkNotificationRead(ctx, "n2"))
	require.NoError(t, db.InsertSilence(ctx, &Silence{StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}))
	require.NoError(t, db.InsertSilence(ctx, &Silence{StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour)}))

	st, err := db.Overview(ctx, dayStart.UnixMilli(), now.UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(4), st.NotificationsTotal)
	assert.Equal(t, int64(3), st.NotificationsToday)
	assert.Equal(t, int64(3), st.NotificationsUnread)
	assert.Equal(t, int64(1), st.NotificationsCritical) // n2 is a recovery
	assert.Equal(t, int64(1), st.ActiveSilences)
	assert.Equal(t, int64(3), st.IngestTokens)
	assert.Equal(t, int64(2), st.ConfiguredSources) // nvr + custom
	assert.Equal(t, int64(1), st.Rules)
	assert.Equal(t, int64(1), st.Channels)
}
func TestFlowStatsAggregatesFullRetainedNotifications(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, id := range []string{"e1", "e2", "e3", "e4"} {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: id, Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: id, FiredAt: time.Now()}))
	}
	for _, n := range []Notification{
		{ID: "n1", EventID: "e1", RuleID: 1, Source: "nvr", Severity: "error"},
		{ID: "n2", EventID: "e2", RuleID: 1, Source: "nvr", Severity: "error"},
		{ID: "n3", EventID: "e3", RuleID: 2, Source: "zbx", Severity: "warning"},
		{ID: "n4", EventID: "e4", RuleID: 0, Source: "orphan", Severity: "info"},
	} {
		require.NoError(t, db.InsertNotification(ctx, &n))
	}
	st, err := db.FlowStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), st.Sources["nvr"])
	assert.Equal(t, int64(1), st.Sources["zbx"])
	assert.Equal(t, int64(1), st.Sources["orphan"])
	assert.Equal(t, int64(2), st.Rules[1])
	assert.Equal(t, int64(1), st.Rules[2])
	assert.Len(t, st.Edges, 2)
	byKey := map[string]int64{}
	for _, e := range st.Edges {
		byKey[e.Source+"/"+strconv.FormatInt(e.RuleID, 10)] = e.Count
	}
	assert.Equal(t, int64(2), byKey["nvr/1"])
	assert.Equal(t, int64(1), byKey["zbx/2"])
}

func TestMarkAllNotificationsRead(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, id := range []string{"e1", "e2"} {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: id, Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: id, FiredAt: time.Now()}))
	}
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: "n1", EventID: "e1", Source: "nvr", Severity: "error"}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: "n2", EventID: "e2", Source: "nvr", Severity: "error"}))
	require.NoError(t, db.MarkNotificationRead(ctx, "n1"))

	n, err := db.MarkAllNotificationsRead(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	st, err := db.Overview(ctx, 0, time.Now().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(0), st.NotificationsUnread)
}
