package store

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuleUpdateAndDelete(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	in := &rule.Rule{Name: "r1", Match: rule.Match{Source: "a"}, Channels: []string{"c"},
		NotifyResolved: true, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, in))

	in.Name = "r1-renamed"
	in.Match.Type = "health.lost"
	in.CooldownSeconds = 60
	in.EscalateAfterSeconds = 300
	in.EscalateTo = []string{"esc1"}
	require.NoError(t, db.UpdateRule(ctx, in))

	got, err := db.GetRule(ctx, in.ID)
	require.NoError(t, err)
	assert.Equal(t, "r1-renamed", got.Name)
	assert.Equal(t, "health.lost", got.Match.Type)
	assert.Equal(t, 60, got.CooldownSeconds)
	assert.Equal(t, []string{"esc1"}, got.EscalateTo)

	require.NoError(t, db.DeleteRule(ctx, in.ID))
	require.Error(t, db.DeleteRule(ctx, in.ID), "deleting again reports no rows")
}

func TestRuleDeleteMissing(t *testing.T) {
	db := openTestDB(t)
	err := db.DeleteRule(context.Background(), 999)
	require.Error(t, err)
}

func TestChannelUpdateDeleteList(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	c := &Channel{Name: "c1", Type: "webhook", ConfigJSON: `{"url":"http://x"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c))

	c.Name = "c1b"
	c.Type = "telegram"
	c.ConfigJSON = `{"token":"t"}`
	require.NoError(t, db.UpdateChannel(ctx, c))

	all, err := db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "c1b", all[0].Name)
	assert.Equal(t, "telegram", all[0].Type)

	enabled, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	assert.Len(t, enabled, 1)

	require.NoError(t, db.DeleteChannel(ctx, c.ID))
	require.Error(t, db.DeleteChannel(ctx, c.ID))
}

func TestDeliveryAuditAndRetention(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t",
		Severity: bellapi.SeverityError, Title: "x", DedupKey: "k", FiredAt: now}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: "error", Title: "t", Body: "b"}
	require.NoError(t, db.InsertNotification(ctx, n))

	dl := &Delivery{NotificationID: n.ID, ChannelName: "c", Status: "failed", Attempt: 2, Error: "boom"}
	require.NoError(t, db.InsertDelivery(ctx, dl))
	require.NotZero(t, dl.ID)

	rows, err := db.ListDeliveries(ctx, n.ID, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "failed", rows[0].Status)
	assert.Equal(t, 2, rows[0].Attempt)
	assert.Equal(t, "boom", rows[0].Error)

	// notification roundtrip via GetNotification
	got, err := db.GetNotification(ctx, n.ID)
	require.NoError(t, err)
	assert.Equal(t, "t", got.Title)
	assert.True(t, got.RuleID == 0)

	// feedback
	require.NoError(t, db.InsertFeedback(ctx, n.ID, "false_positive", "admin"))

	// escalation pending count
	esc := &Escalation{NotificationID: n.ID, DedupKey: "k", DueAt: now.Add(time.Hour)}
	require.NoError(t, db.InsertEscalation(ctx, esc))
	pending, err := db.EscalationsPending(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, pending)

	// retention prunes (deliveries first — children), but notifications
	// referenced by feedback survive (feedback is permanent)
	removed, err := db.DeleteDeliveriesOlderThan(ctx, now.Add(time.Minute).UnixMilli())
	require.NoError(t, err)
	assert.EqualValues(t, 1, removed)
	kept, err := db.DeleteNotificationsOlderThan(ctx, now.Add(time.Minute).UnixMilli())
	require.NoError(t, err)
	assert.EqualValues(t, 0, kept, "feedback holds the notification")

	count, err := db.CountEvents(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
}

func TestGetRuleAndNotificationMissing(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	_, err := db.GetRule(ctx, 999)
	require.Error(t, err)
	_, err = db.GetNotification(ctx, "nope")
	require.Error(t, err)

	// pending escalations on empty DB
	n, err := db.EscalationsPending(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)

	// deliveries for an unknown notification
	rows, err := db.ListDeliveries(ctx, "ghost", 0)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestUpdateChannelHealthRow(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &Channel{Name: "h1", Type: "scout", Enabled: true}))
	require.NoError(t, db.UpdateChannelHealth(ctx, "h1", "degraded"))

	all, err := db.ListChannels(ctx)
	require.NoError(t, err)
	assert.Equal(t, "degraded", all[0].HealthStatus)

}
