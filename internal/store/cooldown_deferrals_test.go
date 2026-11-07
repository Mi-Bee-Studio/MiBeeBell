package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notifyKey records one event of a dedup key plus its notification at
// the given time — the shape LastNotifiedState reads back.
func notifyKey(t *testing.T, db *DB, key string, at time.Time, resolved bool) {
	t.Helper()
	ctx := context.Background()
	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t", Severity: bellapi.SeverityError,
		Title: "t", DedupKey: key, FiredAt: at, CreatedAt: at}
	if resolved {
		rt := at
		ev.ResolvedAt = &rt
	}
	require.NoError(t, db.InsertEvent(ctx, ev))
	require.NoError(t, db.InsertNotification(ctx, &Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID, Severity: ev.Severity, Title: ev.Title, CreatedAt: at}))
}

// The newest notification of a key decides what the user last saw; other
// keys and un-notified events never leak into the answer.
func TestLastNotifiedState(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now()

	st, err := db.LastNotifiedState(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, NotifiedNone, st, "never notified")

	notifyKey(t, db, "k", base, false)
	st, err = db.LastNotifiedState(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, NotifiedFiring, st)

	notifyKey(t, db, "k", base.Add(time.Second), true)
	st, err = db.LastNotifiedState(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, NotifiedResolved, st, "a later resolve wins")

	// an event without a notification (dropped by a gate) changes nothing
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t",
		Severity: bellapi.SeverityError, Title: "t", DedupKey: "k",
		FiredAt: base.Add(2 * time.Second), CreatedAt: base.Add(2 * time.Second)}))
	st, err = db.LastNotifiedState(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, NotifiedResolved, st, "gate-dropped event is not something the user saw")

	notifyKey(t, db, "other", base.Add(3*time.Second), false)
	st, err = db.LastNotifiedState(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, NotifiedResolved, st, "another key's notification is irrelevant")
}

// Deferral lifecycle: due-gated listing, newest event wins without moving
// the due time, stale claims fail, cancel reports existence.
func TestCooldownDeferralLifecycle(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	due := time.Now().Add(time.Minute).Truncate(time.Millisecond)

	require.NoError(t, db.UpsertCooldownDeferral(ctx, CooldownDeferral{DedupKey: "k", EventID: "ev-1", RuleID: 7, DueAt: due}))

	got, err := db.DueCooldownDeferrals(ctx, due.Add(-time.Second), 10)
	require.NoError(t, err)
	assert.Empty(t, got, "not due yet")

	// a newer firing of the same key replaces the event, keeps the due time
	require.NoError(t, db.UpsertCooldownDeferral(ctx, CooldownDeferral{DedupKey: "k", EventID: "ev-2", RuleID: 7, DueAt: due.Add(time.Hour)}))
	got, err = db.DueCooldownDeferrals(ctx, due, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "ev-2", got[0].EventID, "newest content delivered")
	assert.Equal(t, int64(7), got[0].RuleID)
	assert.True(t, got[0].DueAt.Equal(due), "due time never pushed out: %s", got[0].DueAt)

	// claiming with a stale event id fails: a newer firing owns the row
	ok, err := db.ClaimCooldownDeferral(ctx, "k", "ev-1")
	require.NoError(t, err)
	assert.False(t, ok)
	ok, err = db.ClaimCooldownDeferral(ctx, "k", "ev-2")
	require.NoError(t, err)
	assert.True(t, ok)
	got, err = db.DueCooldownDeferrals(ctx, due.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, got, "claimed = removed")

	// cancel reports whether a deferral existed
	ok, err = db.CancelCooldownDeferral(ctx, "k")
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, db.UpsertCooldownDeferral(ctx, CooldownDeferral{DedupKey: "k", EventID: "ev-3", RuleID: 7, DueAt: due}))
	ok, err = db.CancelCooldownDeferral(ctx, "k")
	require.NoError(t, err)
	assert.True(t, ok)
}

// Concurrent beats of a recovering watch: exactly one reports the
// recovery (one resolved event per outage, never a duplicate pair).
func TestTouchHeartbeatRecoveryClaimIsAtomic(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	tok := &IngestToken{Name: "n", Token: "tok-hbcas-444444", DefaultSource: "s", HeartbeatTimeoutS: 60}
	require.NoError(t, db.InsertIngestToken(ctx, tok))
	_, err := db.TouchHeartbeat(ctx, tok.ID) // baseline
	require.NoError(t, err)

	for round := 0; round < 20; round++ {
		require.NoError(t, db.SetHeartbeatState(ctx, tok.ID, HeartbeatAlerted))
		var recovered atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec, err := db.TouchHeartbeat(ctx, tok.ID)
				assert.NoError(t, err)
				if rec {
					recovered.Add(1)
				}
			}()
		}
		wg.Wait()
		require.Equal(t, int32(1), recovered.Load(), "round %d: exactly one beat claims the recovery", round)
	}
}
