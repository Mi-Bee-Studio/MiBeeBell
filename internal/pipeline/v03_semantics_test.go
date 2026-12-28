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

// #114: window queries key on arrival time (CreatedAt), not the sender's
// FiredAt (Alertmanager startsAt), and never break on an out-of-order
// timestamp — a replayed old alarm must not hide newer normal events.
func TestStateWindowsUseArrivalTimeWithoutBreak(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	st := NewState(func() time.Time { return now })

	a := &bellapi.Event{ID: "a", SourceRef: "cam", DedupKey: "k-a",
		FiredAt: now.Add(-20 * time.Second), CreatedAt: now.Add(-20 * time.Second)}
	old := &bellapi.Event{ID: "old", SourceRef: "cam", DedupKey: "k-old",
		FiredAt: now.Add(-24 * time.Hour), CreatedAt: now.Add(-10 * time.Second)}
	b := &bellapi.Event{ID: "b", SourceRef: "cam", DedupKey: "k-b",
		FiredAt: now.Add(-5 * time.Second), CreatedAt: now.Add(-5 * time.Second)}
	st.Append(a)
	st.Append(old)
	st.Append(b)

	got := st.RecentBySourceRef("cam", time.Minute, "none")
	ids := make([]string, 0, len(got))
	for _, ev := range got {
		ids = append(ids, ev.ID)
	}
	assert.ElementsMatch(t, []string{"a", "old", "b"}, ids, "old FiredAt must not truncate the scan")

	refs := st.RecentEvents("k-a", time.Minute)
	require.Len(t, refs, 1)
	assert.Equal(t, "a", refs[0].ID)

	// outside the arrival window: excluded, not truncating others
	farOld := &bellapi.Event{ID: "far", SourceRef: "cam", FiredAt: now.Add(-2 * time.Hour), CreatedAt: now.Add(-2 * time.Hour)}
	st.Append(farOld)
	got = st.RecentBySourceRef("cam", time.Minute, "none")
	assert.Len(t, got, 3, "far-old event excluded, recent ones kept")
}

// #114: dedup merge updates the event's DedupCount (not only events.dedup_count)
// so downstream rendering sees the running ×N count.
func TestDedupGateSetsEventCount(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	g := newDedupGate(nil, frozenClock(now))
	ev := &bellapi.Event{ID: "e1", DedupKey: "k", FiredAt: now, CreatedAt: now}
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.False(t, d.Drop)
	assert.Equal(t, 1, ev.DedupCount, "first occurrence is ×1")

	for i := 2; i <= 30; i++ {
		rep := &bellapi.Event{ID: "e", DedupKey: "k", FiredAt: now, CreatedAt: now}
		d, err = g.Process(context.Background(), rep, nil)
		require.NoError(t, err)
		assert.True(t, d.Drop)
		assert.Equal(t, i, rep.DedupCount, "merged event carries the running count")
	}
	// the initial pointer is not mutated retroactively; rendering resolves
	// the freshest stored count from the dedup key (dispatch test).
	assert.Equal(t, 1, ev.DedupCount)
}

// #108: recent pipeline outcomes record notified / dropped gate reasons for
// setup self-test diagnosis.
func TestRecentOutcomesRecordGateReasons(t *testing.T) {
	rl := offlineRule()
	rig := newRig(t, rl)
	ctx := context.Background()

	ev := offlineEvent(rig.now)
	rig.handle(t, ev)
	outs := rig.runner.RecentOutcomes()
	require.NotEmpty(t, outs)
	assert.Equal(t, "notified", outs[0].Outcome)
	assert.Equal(t, rl.Name, outs[0].Rule)
	assert.NotEmpty(t, outs[0].NotificationID)
	assert.Equal(t, ev.SourceRef, outs[0].SourceRef)

	// silenced event → dropped with the silence gate + reason
	require.NoError(t, rig.db.InsertSilence(ctx, &store.Silence{
		Match: rule.Match{Source: "mibee-nvr"}, StartsAt: rig.now.Add(-time.Minute), EndsAt: rig.now.Add(time.Hour),
	}))
	rig.now = rig.now.Add(time.Minute)
	silenced := offlineEvent(rig.now)
	silenced.SourceRef = "cam-9"
	silenced.Title = "cam-9 down"
	silenced.DedupKey = bellapi.AutoDedupKey("mibee-nvr", "health.lost", "cam-9")
	rig.handle(t, silenced)
	outs = rig.runner.RecentOutcomes()
	require.NotEmpty(t, outs)
	assert.Equal(t, "dropped", outs[0].Outcome)
	assert.Equal(t, "silence", outs[0].Gate)
	assert.Contains(t, outs[0].Reason, "silence #")

	// no matching rule → dropped by routing
	orphan := &bellapi.Event{ID: bellapi.NewEventID(), Source: "other-src", SourceRef: "x", Type: "t",
		Severity: bellapi.SeverityInfo, Title: "orphan", DedupKey: "orphan-key", FiredAt: rig.now, CreatedAt: rig.now}
	rig.handle(t, orphan)
	outs = rig.runner.RecentOutcomes()
	assert.Equal(t, "dropped", outs[0].Outcome)
	assert.Equal(t, "routing", outs[0].Gate)
	assert.Equal(t, "no rule matched", outs[0].Reason)
}
