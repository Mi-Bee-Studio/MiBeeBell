package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type delivRow struct {
	channel string
	status  string
	age     time.Duration
}

// seedDeliveries inserts one notification plus the given delivery rows
// (age = how long ago it was created).
func seedDeliveries(t *testing.T, db *DB, rows []delivRow) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()

	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t",
		Severity: bellapi.SeverityInfo, Title: "x", DedupKey: "k", FiredAt: now}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: "info", Title: "t", Body: "b"}
	require.NoError(t, db.InsertNotification(ctx, n))

	for _, r := range rows {
		dl := &Delivery{NotificationID: n.ID, ChannelName: r.channel, Status: r.status,
			Attempt: 1, CreatedAt: now.Add(-r.age)}
		require.NoError(t, db.InsertDelivery(ctx, dl))
	}
}

func TestListDeliveryStatsAggregatesPerChannel(t *testing.T) {
	db := openTestDB(t)
	seedDeliveries(t, db, []delivRow{
		{"webhook-a", "sent", time.Minute},
		{"webhook-a", "sent", 2 * time.Minute},
		{"webhook-a", "failed", 3 * time.Minute},
		{"webhook-a", "skipped:cooldown", 4 * time.Minute},
		{"bark", "sent", time.Minute},
		// outside the 24h window — must not be counted
		{"webhook-a", "sent", 48 * time.Hour},
	})

	since := time.Now().Add(-24 * time.Hour).UnixMilli()
	stats, err := db.ListDeliveryStats(context.Background(), since)
	require.NoError(t, err)
	require.Len(t, stats, 2, "one row per channel inside the window")

	// ORDER BY channel: "bark" < "webhook-a"
	assert.Equal(t, "bark", stats[0].Channel)
	assert.EqualValues(t, 1, stats[0].Sent)
	assert.Zero(t, stats[0].Failed)
	assert.Zero(t, stats[0].Skipped)

	assert.Equal(t, "webhook-a", stats[1].Channel)
	assert.EqualValues(t, 2, stats[1].Sent)
	assert.EqualValues(t, 1, stats[1].Failed)
	assert.EqualValues(t, 1, stats[1].Skipped, "skipped:* statuses fold into Skipped")
}

func TestListDeliveryStatsEmptyAndClosedDB(t *testing.T) {
	db := openTestDB(t)
	stats, err := db.ListDeliveryStats(context.Background(), 0)
	require.NoError(t, err)
	assert.Empty(t, stats)

	db.Close()
	_, err = db.ListDeliveryStats(context.Background(), 0)
	require.Error(t, err)
}
