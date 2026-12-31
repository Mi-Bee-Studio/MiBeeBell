package pipeline

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// severityFilteredRule only matches error-or-higher events: the resolved
// decoders mark their events info, so recovery pairing must not depend on
// the recovery event matching the rule itself (#107).
func severityFilteredRule() *rule.Rule {
	rl := offlineRule()
	rl.Match = rule.Match{Source: "mibee-nvr", SeverityGte: bellapi.SeverityError}
	rl.CooldownSeconds = 0
	return rl
}

func resolvedFor(ev *bellapi.Event, at time.Time) *bellapi.Event {
	rec := *ev
	rec.ID = bellapi.NewEventID()
	rec.Type = "health.restored"
	rec.Title = "摄像头恢复"
	rec.Severity = bellapi.SeverityInfo
	rec.FiredAt = at
	rec.CreatedAt = at
	rec.ResolvedAt = &at
	return &rec
}

// A recovery whose payload no longer matches a severity_gte=error rule still
// cancels the pending escalation timer, notifies with the paired rule and
// inherits the original alarm severity (docs/api.md §3).
func TestResolvedSeverityInfoStillCancelsEscalationAndNotifies(t *testing.T) {
	rl := severityFilteredRule()
	rl.EscalateAfterSeconds = 60
	rig := newRig(t, rl)
	ctx := context.Background()

	fault := offlineEvent(rig.now)
	rig.handle(t, fault)
	escs, err := rig.db.DueEscalations(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, escs, 1)

	rig.now = rig.now.Add(10 * time.Second)
	resolved := resolvedFor(fault, rig.now)
	rig.handle(t, resolved)

	escs, err = rig.db.DueEscalations(ctx, rig.now.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, escs, "recovery cancelled the pending escalation")

	ns := rig.notifs(t)
	require.Len(t, ns, 2, "recovery notification delivered even though info does not match severity_gte=error")
	rec := ns[0]
	assert.True(t, rec.Resolved)
	assert.Equal(t, rl.Name, ruleNameOf(t, rig, rec.RuleID))
	assert.Equal(t, bellapi.SeverityError, rec.Severity, "recovery keeps the original alarm severity")
}

// After the escalation already fired, the all-clear still reaches the
// escalate_to targets because pairing resolves the firing rule by dedup_key.
func TestResolvedReachesEscalatedTargetsWithSeverityFilteredRule(t *testing.T) {
	rl := severityFilteredRule()
	rl.EscalateAfterSeconds = 1
	rig := newRig(t, rl)
	ctx := context.Background()

	fault := offlineEvent(rig.now)
	rig.handle(t, fault)
	rig.now = rig.now.Add(2 * time.Second)
	require.NoError(t, rig.esc.Sweep(ctx))

	stored, err := rig.db.ListRules(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	rule0 := &stored[0]

	rig.now = rig.now.Add(5 * time.Second)
	resolved := resolvedFor(fault, rig.now)
	rig.handle(t, resolved)

	ns := rig.notifs(t)
	require.Len(t, ns, 2)
	rec := ns[0]
	require.True(t, rec.Resolved)
	assert.Equal(t, stored[0].ID, rec.RuleID, "recovery uses the paired firing rule")
	assert.Equal(t,
		[]string{"wecom-ops", "dingtalk-oncall"},
		DeliveryTargets(ctx, rig.db, resolved, rule0),
		"the paged incident channel receives the all-clear")
}

// A recovery that matches no rule at all still drops the dedup window: a
// fast re-firing of the same key is a new occurrence, not a duplicate.
func TestResolvedUnmatchedForgetsDedupWindow(t *testing.T) {
	rl := severityFilteredRule()
	rl.CooldownSeconds = 1
	rl.DedupSeconds = 60
	rig := newRig(t, rl)

	fault := offlineEvent(rig.now)
	rig.handle(t, fault)

	rig.now = rig.now.Add(2 * time.Second)
	resolved := resolvedFor(fault, rig.now)
	rig.handle(t, resolved)

	rig.now = rig.now.Add(10 * time.Second)
	again := offlineEvent(rig.now)
	again.Title = "摄像头再次离线"
	again.Body = "NVR-01 又一次失联"
	rig.handle(t, again)

	ns := rig.notifs(t)
	require.Len(t, ns, 3, "fault + paired recovery + new occurrence (not merged away)")
	assert.True(t, hasNotificationFor(ns, again.ID), "re-fired fault after resolve notifies")
}

// A held cooldown re-opening is cancelled by a recovery even when the
// recovery payload does not match the rule's severity filter.
func TestResolvedUnmatchedCancelsCooldownDeferral(t *testing.T) {
	rl := severityFilteredRule()
	rl.CooldownSeconds = 300
	rl.DedupSeconds = 60
	rig := newRig(t, rl)
	ctx := context.Background()
	t0 := rig.now

	fault := offlineEvent(t0)
	rig.handle(t, fault)
	rig.now = t0.Add(40 * time.Second)
	rig.handle(t, resolvedFor(fault, rig.now))
	rig.now = t0.Add(90 * time.Second)
	reopen := offlineEvent(rig.now)
	rig.handle(t, reopen)
	due, err := rig.db.DueCooldownDeferrals(ctx, t0.Add(time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, due, 1, "re-opening is held by cooldown")

	rig.now = t0.Add(120 * time.Second)
	rig.handle(t, resolvedFor(fault, rig.now))

	due, err = rig.db.DueCooldownDeferrals(ctx, t0.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, due, "recovery cancelled the held re-opening")

	rig.now = t0.Add(301 * time.Second)
	require.NoError(t, rig.runner.SweepDeferred(ctx))
	assert.False(t, hasNotificationFor(rig.notifs(t), reopen.ID))
}

type recoveryAwareAnalyzer struct {
	mu    sync.Mutex
	calls int
}

func (a *recoveryAwareAnalyzer) Name() string { return "fake/recovery-summary" }
func (a *recoveryAwareAnalyzer) Tier() int    { return 2 }
func (a *recoveryAwareAnalyzer) Analyze(_ context.Context, ev *bellapi.Event) (bellapi.Enrichment, error) {
	a.mu.Lock()
	a.calls++
	a.mu.Unlock()
	if ev.IsResolved() {
		return bellapi.Enrichment{Summary: "NVR-01 的 cam-1 已恢复正常，离线状态解除"}, nil
	}
	return bellapi.Enrichment{Summary: "NVR-01 的 cam-1 离线，请检查供电与网络"}, nil
}

// A recovery notification must get its own AI summary (not the firing one
// cached under the same dedup_key), while keeping the original L0 body.
func TestResolvedNotificationGetsOwnAISummary(t *testing.T) {
	rl := offlineRule()
	rl.CooldownSeconds = 0
	a := &recoveryAwareAnalyzer{}
	rig := newRig(t, rl)
	rig.runner = NewRunner(Config{
		Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour,
		AI: AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10, CacheTTL: time.Minute},
	})

	fault := offlineEvent(rig.now)
	rig.handle(t, fault)
	ns := rig.notifs(t)
	require.Len(t, ns, 1)
	assert.Contains(t, ns[0].Body, "离线，请检查供电")

	rig.now = rig.now.Add(10 * time.Second)
	resolved := resolvedFor(offlineEvent(rig.now), rig.now)
	rig.handle(t, resolved)

	ns = rig.notifs(t)
	require.Len(t, ns, 2)
	rec := ns[0]
	require.True(t, rec.Resolved)
	assert.Contains(t, rec.Body, "已恢复正常", "recovery notification carries its own AI summary")
	assert.NotContains(t, rec.Body, "离线，请检查供电", "firing cache must not leak into the recovery summary")
	assert.Contains(t, rec.Body, "NVR-01 失联", "the original L0 body stays below the summary")
	assert.Equal(t, 2, a.calls, "firing and recovery are analyzed separately")
	assert.Empty(t, rec.AIStatus)
}

// When the analyzer fails, the recovery still notifies with the L0 text,
// keeps the original severity and carries the degradation annotation.
func TestResolvedNotificationDegradesToL0OnAIFailure(t *testing.T) {
	rl := offlineRule()
	rl.CooldownSeconds = 0
	a := &fakeAnalyzer{name: "broken", err: errors.New("boom")}
	rig := newRig(t, rl)
	rig.runner = NewRunner(Config{
		Store: rig.db, Clock: rig.clock, Esc: rig.esc, RulesTTL: time.Hour,
		AI: AIConfig{Analyzers: []bellapi.Analyzer{a}, DailyBudget: 10},
	})

	fault := offlineEvent(rig.now)
	rig.handle(t, fault)
	rig.now = rig.now.Add(10 * time.Second)
	rig.handle(t, resolvedFor(fault, rig.now))

	ns := rig.notifs(t)
	require.Len(t, ns, 2)
	rec := ns[0]
	require.True(t, rec.Resolved)
	assert.Contains(t, rec.Body, "NVR-01 失联", "L0 recovery body survives AI failure")
	assert.Equal(t, bellapi.SeverityError, rec.Severity, "AI never changes the recovery severity")
	assert.Contains(t, rec.AIStatus, "broken:error", "degradation is annotated on the recovery notification")
}

func ruleNameOf(t *testing.T, rig *testRig, id int64) string {
	t.Helper()
	rl, err := rig.db.GetRule(context.Background(), id)
	require.NoError(t, err)
	return rl.Name
}
