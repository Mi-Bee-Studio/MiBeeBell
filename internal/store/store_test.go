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

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "test.db")})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func TestOpenPostgresFailsFast(t *testing.T) {
	_, err := Open(config.Storage{Driver: "postgres"})
	require.ErrorIs(t, err, ErrDriverNotImplemented)
}

func TestDialectAccessorAndPing(t *testing.T) {
	db := openTestDB(t)
	assert.Equal(t, DialectSQLite, db.Dialect())
	require.NoError(t, db.Ping(time.Second))
}

func TestMigrationsForBothDialects(t *testing.T) {
	for _, tc := range []struct {
		d    Dialect
		dir  string
		want string
	}{
		{DialectSQLite, "migrations/sqlite", "001_init.sql"},
		{DialectPostgres, "migrations/postgres", "001_init.sql"},
	} {
		fsys, dir := migrationsFor(tc.d)
		assert.Equal(t, tc.dir, dir)
		migs, err := parseMigrations(fsys, dir)
		require.NoError(t, err)
		require.NotEmpty(t, migs)
		assert.Equal(t, 1, migs[0].version)
		assert.Contains(t, migs[0].name, tc.want)
		assert.NotEmpty(t, migs[0].sqlText)
	}
}

func TestOpenSQLiteBadPath(t *testing.T) {
	// a directory cannot be opened as a database file
	_, err := openSQLite(t.TempDir())
	require.Error(t, err)
}

func TestMigrateAndReposOnClosedDB(t *testing.T) {
	db, err := Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "closed.db")})
	require.NoError(t, err)
	require.NoError(t, db.Migrate(context.Background()))
	db.Close()

	require.Error(t, db.Migrate(context.Background()), "migrate on closed db")
	_, err = db.ListEvents(context.Background(), EventFilter{})
	require.Error(t, err, "list on closed db")
}

func TestOpenPostgresFailsFastAlias(t *testing.T) {
	// uppercase driver name should also fail fast (Normalize)
	_, err := Open(config.Storage{Driver: "Postgres"})
	require.ErrorIs(t, err, ErrDriverNotImplemented)
}

func TestOpenUnknownDriver(t *testing.T) {
	_, err := Open(config.Storage{Driver: "mysql"})
	require.ErrorContains(t, err, "unknown storage driver")
}

func TestRebind(t *testing.T) {
	sqliteDB := &DB{dialect: DialectSQLite}
	assert.Equal(t, "INSERT INTO t VALUES (?, ?)", sqliteDB.Rebind("INSERT INTO t VALUES (?, ?)"))

	pgDB := &DB{dialect: DialectPostgres}
	assert.Equal(t, "INSERT INTO t VALUES ($1, $2)", pgDB.Rebind("INSERT INTO t VALUES (?, ?)"))
	assert.Equal(t, "SELECT 1", pgDB.Rebind("SELECT 1"), "no placeholder → untouched")
}

func TestMigrateIdempotent(t *testing.T) {
	db := openTestDB(t)
	require.NoError(t, db.Migrate(context.Background()), "second run is a no-op")

	var count int
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT COUNT(1) FROM schema_migrations`).Scan(&count))
	assert.Equal(t, 14, count, "every migration recorded exactly once (001..014, 014 = per-token protocols)")
}

func TestEventsRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	now := time.Now()
	in := &bellapi.Event{
		ID:          bellapi.NewEventID(),
		Source:      "mibee-nvr",
		SourceRef:   "cam-livingroom",
		Type:        "health.lost",
		Severity:    bellapi.SeverityError,
		Title:       "客厅摄像头离线",
		Body:        "NVR-01 已失联 10 分钟",
		Tags:        map[string]string{"zone": "home", "camera_name": "客厅"},
		DedupKey:    bellapi.AutoDedupKey("mibee-nvr", "health.lost", "cam-livingroom"),
		DedupCount:  3,
		SnapshotURL: "http://nvr/snap/1.jpg",
		Node:        "bell-a",
		FiredAt:     now,
		RawJSON:     `{"raw":true}`,
	}
	require.NoError(t, db.InsertEvent(ctx, in))

	out, err := db.ListEvents(ctx, EventFilter{Source: "mibee-nvr"})
	require.NoError(t, err)
	require.Len(t, out, 1)

	got := out[0]
	assert.Equal(t, in.ID, got.ID)
	assert.Equal(t, in.Source, got.Source)
	assert.Equal(t, in.DedupKey, got.DedupKey)
	assert.Equal(t, 3, got.DedupCount)
	assert.Equal(t, "bell-a", got.Node)
	assert.Equal(t, map[string]string{"zone": "home", "camera_name": "客厅"}, got.Tags)
	assert.Equal(t, in.SnapshotURL, got.SnapshotURL)
	assert.Equal(t, `{"raw":true}`, got.RawJSON)
	assert.False(t, got.IsResolved(), "no ResolvedAt set")
	assert.Equal(t, in.FiredAt.UnixMilli(), got.FiredAt.UnixMilli())
}

func TestEventsResolvedRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	resolved := now.Add(time.Minute)
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "prometheus", Type: "alert",
		Severity: bellapi.SeverityInfo, Title: "resolved", DedupKey: "k1",
		FiredAt: now, ResolvedAt: &resolved,
	}))

	out, err := db.ListEvents(ctx, EventFilter{DedupKey: "k1"})
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.NotNil(t, out[0].ResolvedAt)
	assert.True(t, out[0].IsResolved())
	assert.Equal(t, resolved.UnixMilli(), out[0].ResolvedAt.UnixMilli())
}

func TestEventsNilTagsStoredAsEmptyJSON(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "custom-x", Type: "t",
		Severity: bellapi.SeverityWarning, Title: "x", DedupKey: "k",
		FiredAt: time.Now(),
	}))
	out, err := db.ListEvents(ctx, EventFilter{DedupKey: "k"})
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, map[string]string{}, out[0].Tags)
}

func TestListEventsFiltersAndOrder(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now()
	for i, src := range []string{"mibee-nvr", "mibee-steward", "mibee-nvr"} {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: bellapi.NewEventID(), Source: src, Type: "t", Severity: bellapi.SeverityWarning,
			Title: "e", DedupKey: "k", FiredAt: base,
			CreatedAt: base.Add(time.Duration(i) * time.Second),
		}))
	}

	all, err := db.ListEvents(ctx, EventFilter{})
	require.NoError(t, err)
	assert.Len(t, all, 3, "default limit fits")

	nvr, err := db.ListEvents(ctx, EventFilter{Source: "mibee-nvr"})
	require.NoError(t, err)
	assert.Len(t, nvr, 2)

	limited, err := db.ListEvents(ctx, EventFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, limited, 2)
	assert.GreaterOrEqual(t, limited[0].CreatedAt.UnixMilli(), limited[1].CreatedAt.UnixMilli(),
		"newest first")

	since, err := db.ListEvents(ctx, EventFilter{Since: base.Add(1500 * time.Millisecond).UnixMilli()})
	require.NoError(t, err)
	assert.Len(t, since, 1)
}

func TestDeleteEventsOlderThan(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now()
	old := &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityInfo,
		Title: "old", DedupKey: "k", FiredAt: base, CreatedAt: base.Add(-48 * time.Hour),
	}
	fresh := &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityInfo,
		Title: "fresh", DedupKey: "k", FiredAt: base, CreatedAt: base,
	}
	require.NoError(t, db.InsertEvent(ctx, old))
	require.NoError(t, db.InsertEvent(ctx, fresh))

	n, err := db.DeleteEventsOlderThan(ctx, base.Add(-24*time.Hour).UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	left, err := db.ListEvents(ctx, EventFilter{})
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, "fresh", left[0].Title)
}

// Events outlive their own retention while a notification still points at
// them: notifications reference events (foreign key) and are kept longer
// (90d vs 30d by default), so a plain age cut failed the whole DELETE the
// day the first notified event aged out — and from then on nothing was
// pruned at all. Unreferenced events still go on time.
func TestDeleteEventsOlderThanKeepsNotifiedEvents(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	old := time.Now().Add(-40 * 24 * time.Hour)
	mk := func(title string) *bellapi.Event {
		ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
			Title: title, DedupKey: title, FiredAt: old, CreatedAt: old}
		require.NoError(t, db.InsertEvent(ctx, ev))
		return ev
	}
	notified := mk("notified")
	mk("dropped-by-gates")
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: bellapi.NewEventID(), EventID: notified.ID,
		Severity: notified.Severity, Title: notified.Title, CreatedAt: old}))

	n, err := db.DeleteEventsOlderThan(ctx, time.Now().Add(-30*24*time.Hour).UnixMilli())
	require.NoError(t, err, "a referenced event must not fail the prune")
	assert.Equal(t, int64(1), n, "only the unreferenced event goes")
	_, err = db.GetEvent(ctx, notified.ID)
	require.NoError(t, err, "the notified event stays with its notification")
}
