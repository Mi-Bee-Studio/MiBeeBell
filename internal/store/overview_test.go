package store

import (
	"context"
	"database/sql"
	"path/filepath"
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
	st, err := db.FlowStats(ctx, 0, time.Now().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(2), st.Sources["nvr"])
	assert.Equal(t, int64(1), st.Sources["zbx"])
	assert.Equal(t, int64(1), st.Sources["orphan"])
	assert.Equal(t, int64(2), st.Rules[1])
	assert.Equal(t, int64(1), st.Rules[2])
	assert.Len(t, st.Edges, 2)
	assert.Equal(t, int64(0), st.PrunedSources)
	byKey := map[string]int64{}
	for _, e := range st.Edges {
		byKey[e.Source+"/"+strconv.FormatInt(e.RuleID, 10)] = e.Count
	}
	assert.Equal(t, int64(2), byKey["nvr/1"])
	assert.Equal(t, int64(1), byKey["zbx/2"])
}

// The activity window folds sources idle for the whole window (and their
// edges / rule counts re-aggregate from the kept rows) without deleting
// anything — the graph's source tier stops resurrecting stale sources.
func TestFlowStatsFoldsStaleSourcesInWindow(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	old := now.AddDate(0, 0, -45) // far outside the 7-day fold window
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: "e1", Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: "k1", FiredAt: now}))
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: "e2", Source: "zbx", Type: "test", Severity: "error", Title: "t", DedupKey: "k2", FiredAt: old}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: "n1", EventID: "e1", RuleID: 1, Source: "nvr", Severity: "error", CreatedAt: now}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: "n2", EventID: "e2", RuleID: 2, Source: "zbx", Severity: "warning", CreatedAt: old}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: "n3", EventID: "e2", RuleID: 1, Source: "zbx", Severity: "warning", CreatedAt: old}))

	st, err := db.FlowStats(ctx, 7, now.UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(1), st.PrunedSources)
	assert.Equal(t, int64(1), st.Sources["nvr"])
	_, zbxShown := st.Sources["zbx"]
	assert.False(t, zbxShown, "stale source must be folded away")
	// rule totals re-aggregate from kept edges only: rule 2 lived solely on zbx
	assert.Equal(t, int64(1), st.Rules[1])
	_, rule2 := st.Rules[2]
	assert.False(t, rule2, "rule fed only by pruned sources must vanish")
	require.Len(t, st.Edges, 1)
	assert.Equal(t, "nvr", st.Edges[0].Source)

	// window disabled → everything is back
	st, err = db.FlowStats(ctx, 0, now.UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(2), st.Sources["zbx"]) // n2 + n3
	assert.Equal(t, int64(0), st.PrunedSources)
	assert.Len(t, st.Edges, 3) // nvr/1 + zbx/2 + zbx/1
}

// A failure on the second query (context canceled when the dashboard closes,
// missing column, busy DB) must return an error, never panic in a deferred
// Close that captured the reassigned rows variable (production panic
// 2026-12-29 / 2026-12-30). The first query succeeds on this partial schema;
// the second one fails because rule_id does not exist.
func TestFlowStatsSecondQueryFailureDoesNotPanic(t *testing.T) {
	db, err := openSQLite(filepath.Join(t.TempDir(), "partial.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE notifications (source TEXT, created_at INTEGER)`)
	require.NoError(t, err)

	var st FlowStats
	require.NotPanics(t, func() {
		st, err = db.FlowStats(context.Background(), 7, time.Now().UnixMilli())
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "flow edges")
	assert.Empty(t, st.Sources)
}

// The 30-day janitor deletes entryless idle sources (notifications with
// their children + events), but never configured sources or rows a
// feedback pin keeps alive (ADR-020).
func TestPurgeStaleSourcesKeepsConfiguredAndFeedback(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	old := now.AddDate(0, 0, -40) // 40d quiet → past the 30d cleanup window
	for _, e := range []*bellapi.Event{
		{ID: "e1", Source: "nvr", Type: "test", Severity: "error", Title: "t", DedupKey: "k1", FiredAt: old},
		{ID: "e2", Source: "zbx", Type: "test", Severity: "error", Title: "t", DedupKey: "k2", FiredAt: old},
		{ID: "e3", Source: "legacy", Type: "test", Severity: "error", Title: "t", DedupKey: "k3", FiredAt: old},
	} {
		require.NoError(t, db.InsertEvent(ctx, e))
	}
	for _, n := range []Notification{
		{ID: "n1", EventID: "e1", Source: "nvr", Severity: "error", CreatedAt: old},
		{ID: "n2", EventID: "e2", Source: "zbx", Severity: "warning", CreatedAt: old},
		{ID: "n3", EventID: "e3", Source: "legacy", Severity: "warning", CreatedAt: old},
	} {
		require.NoError(t, db.InsertNotification(ctx, &n))
	}
	require.NoError(t, db.InsertFeedback(ctx, "n3", "confirm", "tester"))
	require.NoError(t, db.InsertIngestToken(ctx, &IngestToken{Name: "nvr", Token: "tok-nvr-123456", DefaultSource: "nvr"}))

	purged, err := db.PurgeStaleSources(ctx, []string{"nvr"}, now.AddDate(0, 0, -30).UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(2), purged) // zbx + legacy (legacy minus its pinned row)

	mustExist := func(id string) {
		got, err := db.GetNotification(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, got)
	}
	mustGone := func(id string) {
		_, err := db.GetNotification(ctx, id)
		require.ErrorIs(t, err, sql.ErrNoRows)
	}
	mustExist("n1") // configured source is untouchable
	mustExist("n3") // feedback pin keeps the row
	mustGone("n2")  // entryless + idle → purged with children
	var evs int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(1) FROM events`).Scan(&evs))
	assert.Equal(t, int64(2), evs) // e2 gone; e1/e3 survive (nvr + feedback pin)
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

// #121: cron silences count as active even when their nominal ends_at is in
// the past (daily window keeps repeating).
func TestOverviewActiveSilencesIncludesCron(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.InsertSilence(ctx, &Silence{
		StartsAt: now.Add(-72 * time.Hour), EndsAt: now.Add(-48 * time.Hour), CronExpr: "23:00-06:00",
	}))
	st, err := db.Overview(ctx, 0, now.UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(1), st.ActiveSilences)
}
