package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedCenterRow(t *testing.T, db *DB, eventID string) *Notification {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	ev := &bellapi.Event{ID: eventID, Source: "mibee-nvr", SourceRef: "cam-01",
		Type: "motion.person", Severity: "warning", Title: "t", Body: "b",
		DedupKey: "dk-" + eventID, SnapshotURL: "http://nvr/" + eventID + ".jpg",
		FiredAt: now, CreatedAt: now}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &Notification{ID: "n-" + eventID, EventID: eventID, Severity: "warning",
		Title: "t", Body: "b", Lang: "zh-CN", CreatedAt: now,
		SnapshotURL: ev.SnapshotURL, Source: ev.Source, SourceRef: ev.SourceRef}
	require.NoError(t, db.InsertNotification(ctx, n))
	return n
}

func TestNotificationSourceFieldsRoundtrip(t *testing.T) {
	db := openTestDB(t)
	n := seedCenterRow(t, db, "e1")

	got, err := db.ListNotifications(context.Background(), NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "n-e1", got[0].ID)
	assert.Equal(t, "http://nvr/e1.jpg", got[0].SnapshotURL)
	assert.Equal(t, "mibee-nvr", got[0].Source)
	assert.Equal(t, "cam-01", got[0].SourceRef)
	assert.Nil(t, got[0].ReadAt, "fresh notification is unread")

	one, err := db.GetNotification(context.Background(), n.ID)
	require.NoError(t, err)
	assert.Equal(t, "http://nvr/e1.jpg", one.SnapshotURL)
	assert.Nil(t, one.ReadAt)
}

func TestNotificationUnreadFilterAndMarkRead(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	seedCenterRow(t, db, "e1")
	n2 := seedCenterRow(t, db, "e2")

	unread, err := db.ListNotifications(ctx, NotificationFilter{UnreadOnly: true})
	require.NoError(t, err)
	assert.Len(t, unread, 2)

	require.NoError(t, db.MarkNotificationRead(ctx, n2.ID))

	unread, err = db.ListNotifications(ctx, NotificationFilter{UnreadOnly: true})
	require.NoError(t, err)
	require.Len(t, unread, 1)
	assert.Equal(t, "n-e1", unread[0].ID)

	all, err := db.ListNotifications(ctx, NotificationFilter{})
	require.NoError(t, err)
	for _, n := range all {
		if n.ID == "n-e2" {
			require.NotNil(t, n.ReadAt, "read_at recorded")
		} else {
			assert.Nil(t, n.ReadAt)
		}
	}

	// idempotent: marking an already-read notification is not an error
	require.NoError(t, db.MarkNotificationRead(ctx, n2.ID))
}

func TestMarkNotificationReadMissing(t *testing.T) {
	db := openTestDB(t)
	err := db.MarkNotificationRead(context.Background(), "nope")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestLatestNotificationForEvent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	seedCenterRow(t, db, "e1")
	// a second notification for the same event (escalation re-notify)
	later := &Notification{ID: "n-e1-late", EventID: "e1", Severity: "critical",
		Title: "t2", Body: "b2", Lang: "zh-CN", CreatedAt: time.Now().Add(time.Minute)}
	require.NoError(t, db.InsertNotification(ctx, later))

	got, err := db.LatestNotificationForEvent(ctx, "e1")
	require.NoError(t, err)
	assert.Equal(t, "n-e1-late", got.ID, "newest notification wins")

	_, err = db.LatestNotificationForEvent(ctx, "unknown")
	require.ErrorIs(t, err, sql.ErrNoRows)
}
