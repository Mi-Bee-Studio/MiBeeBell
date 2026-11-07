package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testRig struct {
	db     *store.DB
	runner *Runner
	esc    *Service
	clock  func() time.Time
	now    time.Time
}

func newRig(t *testing.T, rl *rule.Rule) *testRig {
	t.Helper()
	db := newTestStore(t)
	ctx := context.Background()
	if rl != nil {
		require.NoError(t, db.InsertRule(ctx, rl))
	}
	rig := &testRig{db: db, now: time.Now()}
	rig.clock = func() time.Time { return rig.now }
	rig.esc = NewService(db, nil, rig.clock)
	rig.runner = NewRunner(Config{
		Store: db, Clock: rig.clock, Esc: rig.esc,
		RulesTTL: time.Hour, // stable rules within a test
	})
	return rig
}

func offlineRule() *rule.Rule {
	return &rule.Rule{
		Name: "nvr-camera-offline", Match: rule.Match{Source: "mibee-nvr", Type: "health.lost"},
		Channels: []string{"wecom-ops"}, CooldownSeconds: 300, DedupSeconds: 60,
		EscalateAfterSeconds: 900, EscalateTo: []string{"dingtalk-oncall"},
		NotifyResolved: true, Enabled: true, Priority: 100,
	}
}

func offlineEvent(at time.Time) *bellapi.Event {
	return &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-nvr", SourceRef: "cam-1",
		Type: "health.lost", Severity: bellapi.SeverityError,
		Title: "客厅摄像头离线", Body: "NVR-01 失联",
		DedupKey: bellapi.AutoDedupKey("mibee-nvr", "health.lost", "cam-1"),
		FiredAt:  at, CreatedAt: at,
	}
}

// handle inserts the event (production sink order) then runs the pipeline.
func (r *testRig) handle(t *testing.T, ev *bellapi.Event) {
	t.Helper()
	ctx := context.Background()
	// notifications carry an FK to events(id): insert first, as the sink does
	require.NoError(t, r.db.InsertEvent(ctx, ev))
	r.runner.Handle(ctx, ev)
}

// M3 acceptance: 30 events in 30 seconds collapse into ONE notification.
func TestThirtyEventsCollapseIntoOneNotification(t *testing.T) {
	rig := newRig(t, offlineRule())
	ctx := context.Background()

	for i := 0; i < 30; i++ {
		rig.now = rig.now.Add(time.Second)
		rig.handle(t, offlineEvent(rig.now))
	}

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, notifs, 1, "30 events in 30s → exactly 1 notification")
	assert.Equal(t, bellapi.SeverityError, notifs[0].Severity)
	assert.NotZero(t, notifs[0].RuleID)

	// merged count written back onto the newest events row
	events, err := rig.db.ListEvents(ctx, store.EventFilter{DedupKey: bellapi.AutoDedupKey("mibee-nvr", "health.lost", "cam-1")})
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, 30, events[0].DedupCount, "all 30 merged occurrences recorded on the newest row")
}

func TestNoRuleNoNotification(t *testing.T) {
	rig := newRig(t, nil)
	rig.handle(t, offlineEvent(rig.now))
	notifs, err := rig.db.ListNotifications(context.Background(), store.NotificationFilter{})
	require.NoError(t, err)
	assert.Empty(t, notifs)
}

func TestCooldownThrottlesAcrossKeys(t *testing.T) {
	rig := newRig(t, offlineRule())
	ctx := context.Background()

	rig.handle(t, offlineEvent(rig.now)) // notifies

	// same rule, different dedup key (different event type), same ref → cooldown drops
	rig.now = rig.now.Add(10 * time.Second)
	other := offlineEvent(rig.now)
	other.Type = "health.freeze"
	other.DedupKey = bellapi.AutoDedupKey("mibee-nvr", "health.freeze", "cam-1")
	rig.handle(t, other)

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, notifs, 1, "cooldown suppresses the flap despite a new dedup key")

	// after the cooldown window it passes again — and the flap that was
	// dropped (a key the user never saw) is not a deferral either
	rig.now = rig.now.Add(6 * time.Minute)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.False(t, hasNotificationFor(rig.notifs(t), other.ID), "never-shown key: anti-flap drop, not deferred")
	rig.handle(t, offlineEvent(rig.now))
	notifs, err = rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, notifs, 2)
}

func TestResolvedCancelsEscalationAndNotifies(t *testing.T) {
	rl := offlineRule()
	rl.EscalateAfterSeconds = 60 // short for the test
	rig := newRig(t, rl)
	ctx := context.Background()

	rig.handle(t, offlineEvent(rig.now))

	escs, err := rig.db.DueEscalations(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, escs, 1, "escalation scheduled for error event")

	// resolved before due → cancelled + resolve notification
	rig.now = rig.now.Add(30 * time.Second)
	resolved := offlineEvent(rig.now)
	rt := rig.now
	resolved.ResolvedAt = &rt
	rig.handle(t, resolved)

	escs, err = rig.db.DueEscalations(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, escs, "resolve cancelled the pending timer")

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, notifs, 2, "alert + resolve notification")
}

func TestEscalationFiresWhenUnresolved(t *testing.T) {
	rl := offlineRule()
	rl.EscalateAfterSeconds = 1
	rig := newRig(t, rl)
	ctx := context.Background()

	rig.handle(t, offlineEvent(rig.now))

	rig.now = rig.now.Add(2 * time.Second)
	require.NoError(t, rig.esc.Sweep(ctx))

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Equal(t, bellapi.SeverityCritical, notifs[0].Severity, "escalated to critical")
	assert.True(t, notifs[0].Escalated)

	// second sweep is a no-op
	rig.now = rig.now.Add(time.Minute)
	require.NoError(t, rig.esc.Sweep(ctx))
	notifs, err = rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, notifs, 1)
}

func TestNotifyResolvedDisabled(t *testing.T) {
	rl := offlineRule()
	rl.NotifyResolved = false
	rig := newRig(t, rl)
	ctx := context.Background()

	rig.handle(t, offlineEvent(rig.now))
	rt := rig.now
	resolved := offlineEvent(rig.now)
	resolved.ResolvedAt = &rt
	rig.handle(t, resolved)

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, notifs, 1, "resolve notification suppressed by rule")
}

func TestSilenceBlocksAlert(t *testing.T) {
	rig := newRig(t, offlineRule())
	ctx := context.Background()

	require.NoError(t, rig.db.InsertSilence(ctx, &store.Silence{
		Match:    rule.Match{Source: "mibee-nvr"},
		StartsAt: rig.now.Add(-time.Minute),
		EndsAt:   rig.now.Add(time.Hour),
	}))

	rig.now = rig.now.Add(2 * time.Second)
	rig.handle(t, offlineEvent(rig.now))

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	assert.Empty(t, notifs, "silenced window eats the alert")
}

func TestPanickingProcessorSkippedChainContinues(t *testing.T) {
	rig := newRig(t, offlineRule())
	ctx := context.Background()

	// a broken gate must fail open: skipped, event still notifies
	rig.runner.procs["panic"] = panicProcessor{}
	rig.runner.postRoute = []string{"panic", "silence", "dedup", "cooldown"}

	rig.handle(t, offlineEvent(rig.now))

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, notifs, 1, "broken gate skipped, alert still delivered")
	assert.NotContains(t, notifs[0].Title, "降级")
}

func TestDegradedNotifyFallback(t *testing.T) {
	rig := newRig(t, offlineRule())
	ctx := context.Background()

	// core-level panic fallback (Handle's recover) — invoked directly here
	ev := offlineEvent(rig.now)
	require.NoError(t, rig.db.InsertEvent(ctx, ev))
	rig.runner.degradedNotify(ctx, ev)

	notifs, err := rig.db.ListNotifications(ctx, store.NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Contains(t, notifs[0].Title, "[管道降级]")
	assert.Zero(t, notifs[0].RuleID)
}

type panicProcessor struct{}

func (panicProcessor) Name() string         { return "panic" }
func (panicProcessor) Stage() bellapi.Stage { return bellapi.StagePreRoute }
func (panicProcessor) Process(_ context.Context, _ *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	panic("boom")
}

// Event-level language (2026-11-02): a sender declares its notification
// language per envelope (`lang`); the notification uses it, falling back to
// the global runner language when unset — multi-team tenants can each get
// their own language from one Bell instance.
func TestNotifyUsesEventLangOverGlobal(t *testing.T) {
	rl := offlineRule()
	var got []*store.Notification
	rig := newRig(t, rl)
	rig.runner = NewRunner(Config{
		Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour,
		Lang: "zh-CN",
		OnNotify: func(_ context.Context, n *store.Notification, _ *bellapi.Event, _ *rule.Rule) {
			got = append(got, n)
		},
	})
	ctx := context.Background()
	ev := &bellapi.Event{
		ID: "e-lang-1", Source: "mibee-nvr", Type: "health.lost",
		Severity: bellapi.SeverityError, Title: "cam offline", Lang: "en-US", DedupKey: "lang-1",
	}
	require.NoError(t, rig.db.InsertEvent(ctx, ev))
	rig.runner.Handle(ctx, ev)
	require.Len(t, got, 1)
	assert.Equal(t, "en-US", got[0].Lang, "event lang wins over global")

	rig.now = rig.now.Add(6 * time.Minute) // clear the rule-level cooldown anchor
	got = nil
	ev2 := &bellapi.Event{
		ID: "e-lang-2", Source: "mibee-nvr", Type: "health.lost",
		Severity: bellapi.SeverityError, Title: "cam offline", SourceRef: "cam-2", DedupKey: "lang-2",
	}
	require.NoError(t, rig.db.InsertEvent(ctx, ev2))
	rig.runner.Handle(ctx, ev2)
	require.Len(t, got, 1)
	assert.Equal(t, "zh-CN", got[0].Lang, "unset event lang falls back to global")
}

// ── cooldown deferral: a re-opened alert is delayed, never eaten ───────

// catchAllRule mirrors the setup wizard's fallback rule: match everything,
// default 5-minute cooldown, recoveries notified.
func catchAllRule() *rule.Rule {
	return &rule.Rule{Name: "catch-all", Channels: []string{"sink"}, CooldownSeconds: 300,
		DedupSeconds: 60, NotifyResolved: true, Enabled: true, Priority: 100}
}

// outage builds a heartbeat-style ref-less outage (resolved=true → its
// recovery): the shape that exposed the bug on a real install — the second
// timeout of a source fell inside the cooldown and was silently dropped,
// leaving "recovered" as the last word while the source was down again.
func outage(source string, at time.Time, resolved bool) *bellapi.Event {
	ev := &bellapi.Event{
		ID: bellapi.NewEventID(), Source: source, Type: "heartbeat.timeout",
		Severity: bellapi.SeverityError, Title: source + " 心跳超时",
		DedupKey: source + "/heartbeat.timeout", FiredAt: at, CreatedAt: at,
	}
	if resolved {
		ev.Title = source + " 心跳恢复"
		rt := at
		ev.ResolvedAt = &rt
	}
	return ev
}

func (r *testRig) notifs(t *testing.T) []store.Notification {
	t.Helper()
	ns, err := r.db.ListNotifications(context.Background(), store.NotificationFilter{})
	require.NoError(t, err)
	return ns
}

func hasNotificationFor(ns []store.Notification, eventID string) bool {
	for _, n := range ns {
		if n.EventID == eventID {
			return true
		}
	}
	return false
}

// fault → recovery → fault inside the window: the second fault is held
// back by the cooldown and delivered once the window ends.
func TestReopenedAlertDeliveredWhenCooldownEnds(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(40 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))
	rig.now = t0.Add(90 * time.Second)
	reopen := outage("e2e-hb", rig.now, false)
	rig.handle(t, reopen)
	require.Len(t, rig.notifs(t), 2, "the re-opening is held back by the cooldown…")

	rig.now = t0.Add(299 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	require.Len(t, rig.notifs(t), 2, "…until the window ends…")

	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	ns := rig.notifs(t)
	require.Len(t, ns, 3, "…then delivered, never eaten")
	assert.True(t, hasNotificationFor(ns, reopen.ID))
	st, err := rig.db.LastNotifiedState(ctx, reopen.DedupKey)
	require.NoError(t, err)
	assert.Equal(t, store.NotifiedFiring, st, "the user's last word is the outage again")

	rig.now = t0.Add(400 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.Len(t, rig.notifs(t), 3, "delivered exactly once")
}

// A recovery before the window ends cancels the held re-opening: the
// outage is over before it was ever shown.
func TestReopenedAlertCancelledByResolve(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(40 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))
	rig.now = t0.Add(90 * time.Second)
	reopen := outage("e2e-hb", rig.now, false)
	rig.handle(t, reopen)
	rig.now = t0.Add(120 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))

	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.False(t, hasNotificationFor(rig.notifs(t), reopen.ID), "cancelled re-opening never delivered")
	due, err := rig.db.DueCooldownDeferrals(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, due)
}

// A silence that starts while the re-opening is held applies at delivery
// time, exactly as it would have to a fresh alert.
func TestDeferredDeliveryHonoursLaterSilence(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(40 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))
	rig.now = t0.Add(90 * time.Second)
	reopen := outage("e2e-hb", rig.now, false)
	rig.handle(t, reopen)

	require.NoError(t, rig.db.InsertSilence(ctx, &store.Silence{
		Match: rule.Match{Source: "e2e-hb"}, StartsAt: t0.Add(200 * time.Second), EndsAt: t0.Add(time.Hour)}))
	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.False(t, hasNotificationFor(rig.notifs(t), reopen.ID), "silenced at delivery time")
	due, err := rig.db.DueCooldownDeferrals(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, due, "a silenced deferral is settled, not retried forever")
}

// The held re-opening is persisted: a restart inside the window (new
// runner, empty memory) still delivers it.
func TestDeferredDeliverySurvivesRestart(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(40 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))
	rig.now = t0.Add(90 * time.Second)
	reopen := outage("e2e-hb", rig.now, false)
	rig.handle(t, reopen)

	restarted := NewRunner(Config{Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour})
	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, restarted.SweepDeferred(ctx))
	assert.True(t, hasNotificationFor(rig.notifs(t), reopen.ID), "delivered after the restart")
}

// A fast flap inside the dedup window (fault, recovery 20s later, fault
// again at 40s): the recovery closes the occurrence, so the second fault is
// not merged away as a duplicate — it reaches the cooldown and is deferred.
func TestFastFlapReopeningSurvivesDedup(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(20 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, true))
	rig.now = t0.Add(40 * time.Second)
	reopen := outage("e2e-hb", rig.now, false)
	rig.handle(t, reopen)

	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.True(t, hasNotificationFor(rig.notifs(t), reopen.ID), "the fast re-opening is delivered, not merged away")
}

// A repeat while the user still sees the alert firing stays a plain drop:
// the deferral only covers state changes, it is no reminder machine.
func TestRepeatWhileFiringIsNotDeferred(t *testing.T) {
	rig := newRig(t, catchAllRule())
	ctx := context.Background()
	t0 := rig.now

	rig.handle(t, outage("e2e-hb", t0, false))
	rig.now = t0.Add(90 * time.Second)
	rig.handle(t, outage("e2e-hb", rig.now, false))

	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.Len(t, rig.notifs(t), 1, "no deferred reminder for an alert already shown firing")
}

// Two ref-less sources under one catch-all rule: the second source's first
// outage passes immediately (the cooldown never spans sources).
func TestCooldownNeverSpansSources(t *testing.T) {
	rig := newRig(t, catchAllRule())
	t0 := rig.now

	rig.handle(t, outage("nvr", t0, false))
	rig.now = t0.Add(10 * time.Second)
	second := outage("backup", rig.now, false)
	rig.handle(t, second)
	assert.True(t, hasNotificationFor(rig.notifs(t), second.ID), "another source's outage is never throttled")
}

// ── recoveries: flagged, and heard by whoever was paged ────────────────

// A recovery notification is stored flagged; a fault never is.
func TestRecoveryNotificationIsFlagged(t *testing.T) {
	rig := newRig(t, offlineRule())
	fault := offlineEvent(rig.now)
	rig.handle(t, fault)
	rig.now = rig.now.Add(30 * time.Second)
	rec := offlineEvent(rig.now)
	rt := rig.now
	rec.ResolvedAt = &rt
	rig.handle(t, rec)

	for _, n := range rig.notifs(t) {
		assert.Equal(t, n.EventID == rec.ID, n.Resolved, "only the recovery is flagged (%s)", n.EventID)
	}
}

// A recovery goes to the escalate_to channels too when its episode was
// escalated — before the fix the paged incident channel never heard the
// all-clear. Unescalated episodes and faults keep the rule's channels.
func TestRecoveryReachesPagedEscalationTargets(t *testing.T) {
	rl := offlineRule() // channels wecom-ops, escalate_to dingtalk-oncall
	rl.EscalateAfterSeconds = 1
	rig := newRig(t, rl)
	ctx := context.Background()
	stored, err := rig.db.ListRules(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	rule0 := &stored[0]

	cam := func(ref string, resolved bool) *bellapi.Event {
		ev := offlineEvent(rig.now)
		ev.SourceRef = ref
		ev.DedupKey = bellapi.AutoDedupKey("mibee-nvr", "health.lost", ref)
		if resolved {
			rt := rig.now
			ev.ResolvedAt = &rt
		}
		return ev
	}

	paged := cam("cam-1", false)
	rig.handle(t, paged)
	assert.Equal(t, []string{"wecom-ops"}, DeliveryTargets(ctx, rig.db, paged, rule0), "a fault: rule channels")
	rig.now = rig.now.Add(2 * time.Second)
	require.NoError(t, rig.esc.Sweep(ctx)) // cam-1 escalates

	quiet := cam("cam-2", false)
	rig.handle(t, quiet)

	rig.now = rig.now.Add(10 * time.Second)
	assert.Equal(t, []string{"wecom-ops", "dingtalk-oncall"},
		DeliveryTargets(ctx, rig.db, cam("cam-1", true), rule0), "escalated episode: the paged channel hears it")
	assert.Equal(t, []string{"wecom-ops"},
		DeliveryTargets(ctx, rig.db, cam("cam-2", true), rule0), "never escalated: rule channels only")

	dup := *rule0
	dup.EscalateTo = []string{"wecom-ops", "dingtalk-oncall"}
	assert.Equal(t, []string{"wecom-ops", "dingtalk-oncall"},
		DeliveryTargets(ctx, rig.db, cam("cam-1", true), &dup), "no duplicate when a channel is in both lists")
	assert.Nil(t, DeliveryTargets(ctx, rig.db, paged, nil), "no rule, no targets")
}
