package store

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedBudgetNotification(t *testing.T, db *DB, id string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: "ev-" + id, Source: "test",
		Type: "t", Severity: bellapi.SeverityError, Title: "x", DedupKey: "dk-" + id,
		FiredAt: time.Now()}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{ID: id, EventID: "ev-" + id,
		Severity: bellapi.SeverityError, Title: "x", Body: "b", Lang: "zh-CN"}))
}

func TestCountChannelSentSince(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	for _, id := range []string{"n1", "n2", "n3", "n4"} {
		seedBudgetNotification(t, db, id)
	}
	mk := func(nid, channel, status string, ago time.Duration) *Delivery {
		return &Delivery{NotificationID: nid, ChannelName: channel, Status: status,
			Attempt: 1, CreatedAt: now.Add(-ago)}
	}
	require.NoError(t, db.InsertDelivery(ctx, mk("n1", "paid", "sent", time.Hour)))
	require.NoError(t, db.InsertDelivery(ctx, mk("n1", "paid", "sent", 30*time.Minute))) // same notification twice: distinct
	require.NoError(t, db.InsertDelivery(ctx, mk("n2", "paid", "sent", time.Hour)))
	require.NoError(t, db.InsertDelivery(ctx, mk("n3", "paid", "failed", time.Hour))) // failures don't burn budget
	require.NoError(t, db.InsertDelivery(ctx, mk("n4", "other", "sent", time.Hour)))  // other channels don't count

	n, err := db.CountChannelSentSince(ctx, "paid", now.Add(-2*time.Hour).UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	// outside the window
	n, err = db.CountChannelSentSince(ctx, "paid", now.Add(-30*time.Minute).UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
}
