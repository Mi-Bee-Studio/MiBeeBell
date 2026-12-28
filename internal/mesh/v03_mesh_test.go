package mesh

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #115: TryClaim is an atomic check-and-take; expired leases are pruned.
func TestTryClaimAtomicAndPrune(t *testing.T) {
	n := New(Config{NodeName: "solo", ClaimLease: time.Minute})
	n.applyClaim("busy", "peer", n.clock().Add(time.Hour))
	assert.False(t, n.TryClaim("busy"), "valid peer lease refuses atomically")
	assert.True(t, n.TryClaim("free"), "free key acquired")
	assert.Equal(t, "solo", n.HolderOf("free"))
	assert.True(t, n.TryClaim("free"), "self renewal allowed")
	assert.True(t, n.TryClaim(""), "empty key is a no-op allow")

	// expired leases are cleaned from the map
	n.mu.Lock()
	for i := 0; i < 50; i++ {
		n.claims[string(rune('a'+i%26))+string(rune('0'+i/26))] = claim{holder: "peer", until: n.clock().Add(-time.Minute)}
	}
	n.mu.Unlock()
	st := n.Status()
	assert.Less(t, st.Claims, 3, "expired leases pruned")
	n.mu.Lock()
	assert.Less(t, len(n.claims), 3)
	n.mu.Unlock()
}

// #115: duplicate silence-upsert messages are content-deduplicated.
func TestSilenceUpsertDeduplicated(t *testing.T) {
	db := newDB(t)
	n := New(Config{NodeName: "me", DB: db})
	d := &delegate{n: n}
	at := time.UnixMilli(1_800_000_000_000)
	s := store.Silence{Match: rule.Match{Source: "x"}, StartsAt: at, EndsAt: at.Add(time.Hour), Comment: "sync"}
	b, err := json.Marshal(msg{T: "silence-upsert", Silence: &s})
	require.NoError(t, err)
	d.NotifyMsg(b)
	d.NotifyMsg(b)
	d.NotifyMsg(b)
	list, err := db.ListSilences(context.Background())
	require.NoError(t, err)
	assert.Len(t, list, 1, "same content key inserted once")
}
