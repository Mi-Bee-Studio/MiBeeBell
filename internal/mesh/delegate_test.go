package mesh

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// TestNotifyMsgDeterministic drives the delegate message handler directly —
// no memberlist, no timing — so CI coverage does not depend on integration
// test races.
func TestNotifyMsgDeterministic(t *testing.T) {
	db := newDB(t)
	n := New(Config{NodeName: "me", DB: db, DeathDelay: time.Second})
	d := &delegate{n: n}
	ctx := context.Background()

	// bad JSON ignored
	d.NotifyMsg([]byte("not-json"))

	// claim applied
	b, _ := json.Marshal(msg{T: "claim", Key: "k", Node: "peer", Until: n.clock().Add(time.Hour).UnixMilli()})
	d.NotifyMsg(b)
	assert.Equal(t, "peer", n.HolderOf("k"))
	assert.False(t, n.CanDeliver("k"))

	// silence upsert applied
	d.NotifyMsg(mustJSON(t, msg{T: "silence-upsert", Silence: &store.Silence{
		Match: rule.Match{Source: "x"}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: "synced",
	}}))
	sil, err := db.ListSilences(ctx)
	require.NoError(t, err)
	require.Len(t, sil, 1)
	assert.Equal(t, "synced", sil[0].Comment)

	// silence delete by content key (async goroutine)
	d.NotifyMsg(mustJSON(t, msg{T: "silence-delete", Key: silenceKey(sil[0])}))
	require.Eventually(t, func() bool {
		sil, err := db.ListSilences(ctx)
		return err == nil && len(sil) == 0
	}, 2*time.Second, 20*time.Millisecond)

	// silence delete with unknown key is a no-op
	d.NotifyMsg(mustJSON(t, msg{T: "silence-delete", Key: "nope"}))

	// snapshot applied (dedup by content; one new row)
	snapAt := time.Now() // one clock reading: two separate time.Now() calls can
	// straddle a millisecond tick, giving the "duplicates" different content keys
	d.NotifyMsg(mustJSON(t, msg{T: "silences-snapshot", Silences: []store.Silence{
		{Match: rule.Match{Source: "s1"}, StartsAt: snapAt, EndsAt: snapAt.Add(time.Hour), Comment: "one"},
		{Match: rule.Match{Source: "s1"}, StartsAt: snapAt, EndsAt: snapAt.Add(time.Hour), Comment: "one"}, // dup
	}}))
	require.Eventually(t, func() bool {
		sil, _ := db.ListSilences(ctx)
		return len(sil) == 1 && sil[0].Comment == "one"
	}, 2*time.Second, 20*time.Millisecond)

	// silences-request without a list is a no-op (node not started)
	d.NotifyMsg(mustJSON(t, msg{T: "silences-request", Node: "peer"}))
	time.Sleep(50 * time.Millisecond)
}

func TestBroadcastSilenceAPIs(t *testing.T) {
	db := newDB(t)
	n := New(Config{NodeName: "me", DB: db, DeathDelay: time.Second})
	// not started: broadcast is a safe no-op
	n.BroadcastSilenceUpsert(store.Silence{Match: rule.Match{Source: "x"}, Comment: "c"})
	n.BroadcastSilenceDelete(store.Silence{Match: rule.Match{Source: "x"}, Comment: "c"})
	n.Stop()
}

func TestApplySnapshotDedupAndInsertError(t *testing.T) {
	db := newDB(t)
	n := New(Config{NodeName: "me", DB: db})
	existing := store.Silence{Match: rule.Match{Source: "dup"}, StartsAt: time.UnixMilli(1), EndsAt: time.UnixMilli(2), Comment: "have"}
	require.NoError(t, db.InsertSilence(context.Background(), &existing))

	n.applySnapshot([]store.Silence{
		existing, // deduped
		{Match: rule.Match{Source: "new"}, StartsAt: time.UnixMilli(1), EndsAt: time.UnixMilli(2), Comment: "new"},
	})
	sil, _ := db.ListSilences(context.Background())
	assert.Len(t, sil, 2)
}

func mustJSON(t *testing.T, m msg) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return b
}
