package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The resolved flag round-trips through every notification read path.
func TestNotificationResolvedRoundTrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	at := time.Now()
	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
		Title: "恢复", DedupKey: "k", FiredAt: at, CreatedAt: at, ResolvedAt: &at}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: ev.Severity, Title: ev.Title,
		Resolved: true, CreatedAt: at}
	require.NoError(t, db.InsertNotification(ctx, n))

	got, err := db.GetNotification(ctx, n.ID)
	require.NoError(t, err)
	assert.True(t, got.Resolved, "GetNotification")
	list, err := db.ListNotifications(ctx, NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].Resolved, "ListNotifications")
	latest, err := db.LatestNotificationForEvent(ctx, ev.ID)
	require.NoError(t, err)
	assert.True(t, latest.Resolved, "LatestNotificationForEvent")
}

// A database written by the release before the flag (schema v7) is
// backfilled on upgrade: recoveries become resolved, faults stay firing.
func TestMigration008BackfillsResolvedHistory(t *testing.T) {
	db, err := Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "upgrade.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	// bring the schema to v7 exactly as the previous release left it
	migs, err := parseMigrations(sqliteMigrations, "migrations/sqlite")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE schema_migrations (
		version INTEGER NOT NULL PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`)
	require.NoError(t, err)
	for _, m := range migs {
		if m.version >= 8 {
			break
		}
		_, err := db.ExecContext(ctx, m.sqlText)
		require.NoError(t, err, m.name)
		_, err = db.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, 0)`, m.version, m.name)
		require.NoError(t, err)
	}

	// history written by the old binary: a fault and its recovery
	at := time.Now()
	fault := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
		Title: "超时", DedupKey: "k", FiredAt: at, CreatedAt: at}
	rec := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
		Title: "恢复", DedupKey: "k", FiredAt: at, CreatedAt: at, ResolvedAt: &at}
	for _, ev := range []*bellapi.Event{fault, rec} {
		require.NoError(t, db.InsertEvent(ctx, ev))
		_, err := db.ExecContext(ctx, `INSERT INTO notifications
			(id, event_id, rule_id, severity, title, body, lang, escalated, created_at, snapshot_url, source, source_ref, ai_status, trace_id)
			VALUES (?, ?, 0, ?, ?, '', 'zh-CN', 0, ?, '', 's', '', '', '')`,
			"n-"+ev.ID, ev.ID, ev.Severity, ev.Title, at.UnixMilli())
		require.NoError(t, err)
	}

	require.NoError(t, db.Migrate(ctx), "upgrade applies 008")

	gotFault, err := db.GetNotification(ctx, "n-"+fault.ID)
	require.NoError(t, err)
	assert.False(t, gotFault.Resolved, "a fault stays a fault")
	gotRec, err := db.GetNotification(ctx, "n-"+rec.ID)
	require.NoError(t, err)
	assert.True(t, gotRec.Resolved, "history recovery backfilled")
}

// LastFiringEscalated answers for the newest FIRING notification of a key —
// a recovery row never counts, and no firing row at all is "not escalated".
func TestLastFiringEscalated(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now()

	esc, err := db.LastFiringEscalated(ctx, "k")
	require.NoError(t, err)
	assert.False(t, esc, "never notified")

	put := func(at time.Time, resolved, escalated bool) {
		ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
			Title: "t", DedupKey: "k", FiredAt: at, CreatedAt: at}
		if resolved {
			rt := at
			ev.ResolvedAt = &rt
		}
		require.NoError(t, db.InsertEvent(ctx, ev))
		require.NoError(t, db.InsertNotification(ctx, &Notification{ID: bellapi.NewEventID(), EventID: ev.ID,
			Severity: ev.Severity, Title: ev.Title, Resolved: resolved, Escalated: escalated, CreatedAt: at}))
	}

	put(base, false, true) // fault, escalated
	esc, err = db.LastFiringEscalated(ctx, "k")
	require.NoError(t, err)
	assert.True(t, esc)

	put(base.Add(time.Second), true, false) // its recovery: not a firing row
	esc, err = db.LastFiringEscalated(ctx, "k")
	require.NoError(t, err)
	assert.True(t, esc, "the recovery row is ignored")

	put(base.Add(2*time.Second), false, false) // next episode, not escalated
	esc, err = db.LastFiringEscalated(ctx, "k")
	require.NoError(t, err)
	assert.False(t, esc, "newest firing decides")
}
