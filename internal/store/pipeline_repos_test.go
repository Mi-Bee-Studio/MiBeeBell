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

func TestRulesRoundtripAndDefaults(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	in := &rule.Rule{
		Name:                 "nvr-camera-offline",
		Match:                rule.Match{Source: "mibee-nvr", Type: "health.lost", SeverityGte: "warning", Tags: map[string]string{"zone": "home"}},
		Channels:             []string{"wecom-ops", "scout"},
		EscalateAfterSeconds: 900,
		EscalateTo:           []string{"dingtalk-oncall"},
		NotifyResolved:       true,
		Enabled:              true,
	}
	require.NoError(t, db.InsertRule(ctx, in))
	require.NotZero(t, in.ID)

	got, err := db.ListRules(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	r := got[0]
	assert.Equal(t, "nvr-camera-offline", r.Name)
	assert.Equal(t, "mibee-nvr", r.Match.Source)
	assert.Equal(t, "health.lost", r.Match.Type)
	assert.Equal(t, map[string]string{"zone": "home"}, r.Match.Tags)
	assert.Equal(t, []string{"wecom-ops", "scout"}, r.Channels)
	assert.Equal(t, []string{"dingtalk-oncall"}, r.EscalateTo)
	assert.Equal(t, 900, r.EscalateAfterSeconds)
	assert.Equal(t, 300, r.CooldownSeconds, "default cooldown")
	assert.Equal(t, 60, r.DedupSeconds, "default dedup")
	assert.Equal(t, 1, r.PersistFilter, "default persist filter (v0.3 unified)")
	assert.True(t, r.NotifyResolved)
	assert.True(t, r.Enabled)

	n, err := db.CountRules(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

func TestRuleLastTriggeredPersists(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	in := &rule.Rule{Name: "r1", Channels: []string{"c"}, Enabled: true, NotifyResolved: true}
	require.NoError(t, db.InsertRule(ctx, in))

	at, err := db.RuleLastTriggered(ctx, in.ID)
	require.NoError(t, err)
	assert.True(t, at.IsZero(), "never triggered")

	when := time.Now().Add(-2 * time.Minute)
	require.NoError(t, db.UpdateRuleLastTriggered(ctx, in.ID, when))
	at, err = db.RuleLastTriggered(ctx, in.ID)
	require.NoError(t, err)
	assert.Equal(t, when.UnixMilli(), at.UnixMilli(), "cooldown anchor survives restart")
}

func TestSilencesRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	in := &Silence{
		Match:     rule.Match{Source: "mibee-nvr"},
		StartsAt:  time.Now(),
		EndsAt:    time.Now().Add(time.Hour),
		CronExpr:  "02:00-03:00",
		CreatedBy: "admin",
		Comment:   "夜间维护",
	}
	require.NoError(t, db.InsertSilence(ctx, in))
	require.NotZero(t, in.ID)

	got, err := db.ListSilences(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "mibee-nvr", got[0].Match.Source)
	assert.Equal(t, "02:00-03:00", got[0].CronExpr)
	assert.Equal(t, "夜间维护", got[0].Comment)
	assert.Equal(t, in.StartsAt.UnixMilli(), got[0].StartsAt.UnixMilli())

	require.NoError(t, db.DeleteSilence(ctx, in.ID))
	got, err = db.ListSilences(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestNotificationsAndEscalations(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	ev := &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
		Title: "x", DedupKey: "k", FiredAt: time.Now(),
	}
	require.NoError(t, db.InsertEvent(ctx, ev))

	n := &Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID, RuleID: 1,
		Severity: bellapi.SeverityError, Title: "t", Body: "b", Lang: "zh-CN",
	}
	require.NoError(t, db.InsertNotification(ctx, n))

	esc := &Escalation{NotificationID: n.ID, DedupKey: "k", DueAt: time.Now().Add(time.Hour)}
	require.NoError(t, db.InsertEscalation(ctx, esc))
	require.NotZero(t, esc.ID)

	// not due yet
	due, err := db.DueEscalations(ctx, time.Now(), 10)
	require.NoError(t, err)
	assert.Empty(t, due)

	// resolved cancels the timer
	cancelled, err := db.CancelEscalationsByKey(ctx, "k")
	require.NoError(t, err)
	assert.EqualValues(t, 1, cancelled)
	due, err = db.DueEscalations(ctx, time.Now().Add(2*time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, due, "cancelled timers never fire")

	// fresh timer that becomes due
	esc2 := &Escalation{NotificationID: n.ID, DedupKey: "k2", DueAt: time.Now().Add(-time.Minute)}
	require.NoError(t, db.InsertEscalation(ctx, esc2))
	due, err = db.DueEscalations(ctx, time.Now(), 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.NoError(t, db.MarkEscalationFired(ctx, due[0].ID))
	due, err = db.DueEscalations(ctx, time.Now(), 10)
	require.NoError(t, err)
	assert.Empty(t, due)

	require.NoError(t, db.MarkNotificationEscalated(ctx, n.ID, bellapi.SeverityCritical))
	list, err := db.ListNotifications(ctx, NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, bellapi.SeverityCritical, list[0].Severity)
	assert.True(t, list[0].Escalated)
}

func TestChannelsSeedRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	n, err := db.CountChannels(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)

	in := &Channel{Name: "wecom-ops", Type: "wecom_robot", ConfigJSON: `{"key":"enc:xxx"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, in))

	got, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "wecom-ops", got[0].Name)
	assert.Equal(t, "ok", got[0].HealthStatus)
}

func TestUpdateEventDedupCount(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	for i := 0; i < 3; i++ {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityWarning,
			Title: "e", DedupKey: "dk", DedupCount: 1, FiredAt: now,
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}))
	}
	require.NoError(t, db.UpdateEventDedupCount(ctx, "dk", 30))
	out, err := db.ListEvents(ctx, EventFilter{DedupKey: "dk"})
	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.Equal(t, 30, out[0].DedupCount, "newest row carries the merged count")
	assert.Equal(t, 1, out[1].DedupCount)
}
