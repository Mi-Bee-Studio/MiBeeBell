package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleSubscription(name string) *Subscription {
	return &Subscription{
		Name:           name,
		Match:          rule.Match{Source: "mibee-nvr", SeverityGte: "error", Expr: "zone = lab"},
		Channel:        "ntfy-ops",
		Overrides:      map[string]string{"topic": "zhang-night"},
		QuietHours:     "23:00-07:00",
		CriticalBypass: true,
		QuietDigest:    true,
		NotifyResolved: true,
		Enabled:        true,
	}
}

func TestSubscriptionCRUD(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	s := sampleSubscription("张三")
	require.NoError(t, db.InsertSubscription(ctx, s))
	require.NotZero(t, s.ID)

	list, err := db.ListSubscriptions(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	got := list[0]
	assert.Equal(t, "张三", got.Name)
	assert.Equal(t, s.Match, got.Match, "selector round-trips (expression guard stripped on read)")
	assert.Equal(t, "ntfy-ops", got.Channel)
	assert.Equal(t, map[string]string{"topic": "zhang-night"}, got.Overrides)
	assert.Equal(t, "23:00-07:00", got.QuietHours)
	assert.True(t, got.CriticalBypass)
	assert.True(t, got.QuietDigest)
	assert.True(t, got.NotifyResolved)
	assert.True(t, got.Enabled)
	assert.False(t, got.CreatedAt.IsZero())

	one, err := db.GetSubscription(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, got.Name, one.Name)

	got.Name = "张三-夜班"
	got.Overrides = nil
	got.QuietHours = ""
	got.CriticalBypass = false
	got.QuietDigest = false
	got.NotifyResolved = false
	got.Enabled = false
	require.NoError(t, db.UpdateSubscription(ctx, &got))
	again, err := db.GetSubscription(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, "张三-夜班", again.Name)
	assert.Empty(t, again.Overrides)
	assert.Empty(t, again.QuietHours)
	assert.False(t, again.CriticalBypass)
	assert.False(t, again.QuietDigest)
	assert.False(t, again.NotifyResolved)
	assert.False(t, again.Enabled)

	require.NoError(t, db.DeleteSubscription(ctx, s.ID))
	_, err = db.GetSubscription(ctx, s.ID)
	require.Error(t, err)
	require.Error(t, db.DeleteSubscription(ctx, s.ID), "deleting twice reports not found")
	require.Error(t, db.UpdateSubscription(ctx, &got), "updating a deleted row reports not found")
}

func TestSubscriptionNameUnique(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertSubscription(ctx, sampleSubscription("dup")))
	require.Error(t, db.InsertSubscription(ctx, sampleSubscription("dup")))
}

// Recipient overrides can be credentials (a Bark device key, a Pushover
// user key): with a cipher installed they are sealed at rest exactly like
// channel config and read back in plaintext.
func TestSubscriptionOverridesEncryptedAtRest(t *testing.T) {
	db := openTestDB(t)
	db.SetCrypto(cipher(t))
	ctx := context.Background()

	s := sampleSubscription("bark-user")
	s.Channel = "bark"
	s.Overrides = map[string]string{"key": "device-secret"}
	require.NoError(t, db.InsertSubscription(ctx, s))

	var raw string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT overrides_json FROM subscriptions WHERE id = ?`, s.ID).Scan(&raw))
	var atRest map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &atRest))
	assert.Contains(t, atRest["key"], "enc:", "credential override sealed at rest")

	got, err := db.GetSubscription(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, "device-secret", got.Overrides["key"])
}

func putNotification(t *testing.T, db *DB, dedupKey, severity, title string, resolved bool, at time.Time) (*bellapi.Event, *Notification) {
	t.Helper()
	ctx := context.Background()
	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "src", Type: "t", Severity: severity,
		Title: title, DedupKey: dedupKey, FiredAt: at, CreatedAt: at}
	if resolved {
		rt := at
		ev.ResolvedAt = &rt
	}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: severity, Title: title,
		Source: "src", Resolved: resolved, CreatedAt: at}
	require.NoError(t, db.InsertNotification(ctx, n))
	return ev, n
}

func TestRecipientLedgerHeldLifecycle(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	s := sampleSubscription("夜班")
	require.NoError(t, db.InsertSubscription(ctx, s))
	other := sampleSubscription("白班")
	require.NoError(t, db.InsertSubscription(ctx, other))

	base := time.Now().Add(-time.Hour)
	_, n1 := putNotification(t, db, "k1", "error", "NVR 离线", false, base)
	_, n2 := putNotification(t, db, "k2", "warning", "磁盘 85%", false, base.Add(time.Minute))
	_, n3 := putNotification(t, db, "k1", "error", "NVR 离线", true, base.Add(2*time.Minute))
	_, n4 := putNotification(t, db, "k3", "info", "巡检完成", false, base.Add(3*time.Minute))

	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n1.ID, SubscriptionID: s.ID, DedupKey: "k1", Outcome: RecipientHeld}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n2.ID, SubscriptionID: s.ID, DedupKey: "k2", Outcome: RecipientHeld}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n3.ID, SubscriptionID: s.ID, DedupKey: "k1", Outcome: RecipientHeld}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n4.ID, SubscriptionID: s.ID, DedupKey: "k3", Outcome: RecipientDropped}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n4.ID, SubscriptionID: other.ID, DedupKey: "k3", Outcome: RecipientDelivered}))

	ids, err := db.SubscriptionsWithHeld(ctx)
	require.NoError(t, err)
	assert.Equal(t, []int64{s.ID}, ids, "only unflushed held rows count")

	held, err := db.HeldRecipients(ctx, s.ID)
	require.NoError(t, err)
	require.Len(t, held, 3, "dropped rows are not held")
	assert.Equal(t, n1.ID, held[0].NotificationID, "oldest first")
	assert.Equal(t, "NVR 离线", held[0].Title)
	assert.Equal(t, "error", held[0].Severity)
	assert.Equal(t, "src", held[0].Source)
	assert.Equal(t, "k1", held[0].DedupKey)
	assert.False(t, held[0].Resolved)
	assert.True(t, held[2].Resolved, "the recovery is held too, flagged resolved")

	require.NoError(t, db.MarkRecipientsFlushed(ctx, []int64{held[0].ID, held[1].ID, held[2].ID}, time.Now()))
	held, err = db.HeldRecipients(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, held)
	ids, err = db.SubscriptionsWithHeld(ctx)
	require.NoError(t, err)
	assert.Empty(t, ids)
	require.NoError(t, db.MarkRecipientsFlushed(ctx, nil, time.Now()), "empty batch is a no-op")
}

// Deleting a subscription discards whatever it still holds for its quiet
// hours summary (nobody is left to receive it); the delivered/dropped
// ledger stays as history.
func TestDeleteSubscriptionDiscardsHeld(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	s := sampleSubscription("tmp")
	require.NoError(t, db.InsertSubscription(ctx, s))
	_, n := putNotification(t, db, "k", "warning", "w", false, time.Now())
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n.ID, SubscriptionID: s.ID, DedupKey: "k", Outcome: RecipientHeld}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{NotificationID: n.ID, SubscriptionID: s.ID, DedupKey: "k", Outcome: RecipientDelivered}))

	require.NoError(t, db.DeleteSubscription(ctx, s.ID))
	ids, err := db.SubscriptionsWithHeld(ctx)
	require.NoError(t, err)
	assert.Empty(t, ids)
	var n2 int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(1) FROM notification_recipients WHERE subscription_id = ?`, s.ID).Scan(&n2))
	assert.Equal(t, 1, n2, "the delivered row stays as history")
}

func TestDeliveryCarriesSubscription(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	_, n := putNotification(t, db, "k", "error", "x", false, time.Now())
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n.ID, ChannelName: "ntfy-ops", Status: "sent", Attempt: 1}))
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n.ID, ChannelName: "ntfy-ops", Status: "sent", Attempt: 1, SubscriptionID: 7}))

	rows, err := db.ListDeliveries(ctx, n.ID, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, int64(7), rows[0].SubscriptionID, "newest first: the subscriber delivery")
	assert.Zero(t, rows[1].SubscriptionID, "a rule delivery has no subscription")
}

func TestSubscriptionStats(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	s := sampleSubscription("统计")
	require.NoError(t, db.InsertSubscription(ctx, s))
	now := time.Now()
	_, n1 := putNotification(t, db, "a", "error", "a", false, now)
	_, n2 := putNotification(t, db, "b", "warning", "b", false, now)
	_, n3 := putNotification(t, db, "c", "info", "c", false, now)
	for _, r := range []Recipient{
		{NotificationID: n1.ID, SubscriptionID: s.ID, Outcome: RecipientDelivered},
		{NotificationID: n2.ID, SubscriptionID: s.ID, Outcome: RecipientHeld},
		{NotificationID: n3.ID, SubscriptionID: s.ID, Outcome: RecipientDropped},
	} {
		require.NoError(t, db.InsertRecipient(ctx, r))
	}
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n1.ID, ChannelName: "x", Status: "failed", Attempt: 1, SubscriptionID: s.ID}))
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n1.ID, ChannelName: "x", Status: "sent", Attempt: 2, SubscriptionID: s.ID}))
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n1.ID, ChannelName: "x", Status: "sent", Attempt: 1}))

	stats, err := db.ListSubscriptionStats(ctx, now.Add(-time.Hour).UnixMilli())
	require.NoError(t, err)
	st := stats[s.ID]
	assert.Equal(t, int64(1), st.Delivered)
	assert.Equal(t, int64(1), st.Held)
	assert.Equal(t, int64(1), st.Dropped)
	assert.Equal(t, int64(1), st.Sent, "rule deliveries are not counted for the subscriber")
	assert.Equal(t, int64(1), st.Failed)

	stats, err = db.ListSubscriptionStats(ctx, now.Add(time.Hour).UnixMilli())
	require.NoError(t, err)
	assert.Empty(t, stats, "window excludes older rows")
}

func TestLastFiringEvent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ev, err := db.LastFiringEvent(ctx, "k")
	require.NoError(t, err)
	assert.Nil(t, ev, "never notified")

	base := time.Now()
	fault, _ := putNotification(t, db, "k", "critical", "宕机", false, base)
	putNotification(t, db, "k", "info", "宕机", true, base.Add(time.Second))
	putNotification(t, db, "other", "error", "x", false, base.Add(2*time.Second))

	ev, err = db.LastFiringEvent(ctx, "k")
	require.NoError(t, err)
	require.NotNil(t, ev)
	assert.Equal(t, fault.ID, ev.ID, "the recovery is skipped, other keys ignored")
	assert.Equal(t, "critical", ev.Severity)
}

// Retention used to trip the foreign keys: a notification older than the
// cutoff that still had an escalation timer (never pruned) or a delivery
// row (deliveries kept forever) made the whole DELETE fail, so nothing was
// pruned again. The children go first now; recipients age out alongside.
func TestRetentionPrunesNotificationChildren(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	old := time.Now().Add(-100 * 24 * time.Hour)
	_, n := putNotification(t, db, "k", "error", "old", false, old)
	require.NoError(t, db.InsertEscalation(ctx, &Escalation{NotificationID: n.ID, DedupKey: "k", DueAt: old}))
	require.NoError(t, db.InsertDelivery(ctx, &Delivery{NotificationID: n.ID, ChannelName: "c", Status: "sent", CreatedAt: old}))
	_, keep := putNotification(t, db, "k2", "error", "new", false, time.Now())
	require.NoError(t, db.InsertEscalation(ctx, &Escalation{NotificationID: keep.ID, DedupKey: "k2", DueAt: time.Now()}))

	_, err := db.ExecContext(ctx, `INSERT INTO notification_recipients
		(notification_id, subscription_id, dedup_key, outcome, created_at) VALUES (?, 1, 'k', 'delivered', ?)`, n.ID, old.UnixMilli())
	require.NoError(t, err)

	cutoff := time.Now().Add(-90 * 24 * time.Hour).UnixMilli()
	pruned, err := db.DeleteRecipientsOlderThan(ctx, cutoff)
	require.NoError(t, err)
	assert.Equal(t, int64(1), pruned)

	gone, err := db.DeleteNotificationsOlderThan(ctx, cutoff)
	require.NoError(t, err, "children must not block the prune")
	assert.Equal(t, int64(1), gone)
	_, err = db.GetNotification(ctx, keep.ID)
	require.NoError(t, err, "newer notifications stay")
	pending, err := db.EscalationsPending(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), pending, "only the kept notification's timer remains")
}
