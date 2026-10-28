package mesh

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type recorder struct {
	mu     sync.Mutex
	events []*bellapi.Event
}

func (r *recorder) Publish(ev *bellapi.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recorder) all() []*bellapi.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*bellapi.Event(nil), r.events...)
}

func newDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "mesh.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func startNode(t *testing.T, name string, db *store.DB, rec *recorder, peers []string, deathDelay time.Duration) *Node {
	t.Helper()
	// Windows-only flake: OS port-exclusion ranges can still eat a bind that
	// passed the dual-protocol probe microseconds earlier (concurrent test
	// sockets race for the just-closed port). Production (Linux) never sees
	// this; retries keep the suite deterministic enough locally.
	var n *Node
	var err error
	for range 3 {
		n = New(Config{
			BindAddr: "127.0.0.1", NodeName: name, Peers: peers, Bus: rec, DB: db,
			DeathDelay: deathDelay, ClaimLease: 90 * time.Second,
		})
		if err = n.Start(); err == nil {
			break
		}
	}
	require.NoError(t, err)
	t.Cleanup(n.Stop)
	return n
}

func bindAddr(n *Node) string {
	// memberlist does not expose BindAddr; reconstruct from our own member
	if n.cfg.BindPort != 0 {
		return "127.0.0.1:" + itoa(n.cfg.BindPort)
	}
	for _, m := range n.list.Load().Members() {
		if m.Name == n.cfg.NodeName {
			return m.Addr.String() + ":" + itoa(int(m.Port))
		}
	}
	return ""
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	b := []byte{}
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestTwoNodesClaimsExcludeEachOther(t *testing.T) {
	recA, recB := &recorder{}, &recorder{}
	dbA, dbB := newDB(t), newDB(t)

	a := startNode(t, "bell-a", dbA, recA, nil, time.Second)
	addrA := bindAddr(a)
	require.NotEmpty(t, addrA)

	b := startNode(t, "bell-b", dbB, recB, []string{addrA}, time.Second)

	// wait for mutual membership
	require.Eventually(t, func() bool {
		return len(a.Members()) == 2 && len(b.Members()) == 2
	}, 5*time.Second, 50*time.Millisecond, "both nodes see each other")

	// A claims a key; B must see the lease and refuse
	a.Claim("k1")
	require.Eventually(t, func() bool { return b.HolderOf("k1") == "bell-a" }, 3*time.Second, 20*time.Millisecond)
	assert.True(t, a.CanDeliver("k1"), "holder can deliver")
	assert.False(t, b.CanDeliver("k1"), "peer must not deliver")

	// an expired lease means takeover
	expire(b, "k1")
	assert.True(t, b.CanDeliver("k1"), "expired lease → takeover allowed")
}

func expire(n *Node, key string) {
	n.mu.Lock()
	c := n.claims[key]
	c.until = n.clock().Add(-time.Minute)
	n.claims[key] = c
	n.mu.Unlock()
}

func TestNodeDownDeadManSwitch(t *testing.T) {
	recA := &recorder{}
	dbA := newDB(t)

	a := startNode(t, "bell-a", dbA, recA, nil, 300*time.Millisecond)
	addrA := bindAddr(a)

	recB := &recorder{}
	dbB := newDB(t)
	b := startNode(t, "bell-b", dbB, recB, []string{addrA}, 300*time.Millisecond)

	require.Eventually(t, func() bool {
		return len(a.Members()) == 2 && len(b.Members()) == 2
	}, 5*time.Second, 50*time.Millisecond)

	// kill A hard; B must emit node_down after the grace window
	require.NoError(t, a.list.Load().Shutdown())

	require.Eventually(t, func() bool {
		for _, ev := range recB.all() {
			if ev.Type == "bell.node_down" && ev.SourceRef == "bell-a" {
				return true
			}
		}
		return false
	}, 8*time.Second, 100*time.Millisecond, "survivor emits node_down")

	// exactly one node_down (no duplicates from SWIM retries)
	time.Sleep(500 * time.Millisecond)
	count := 0
	for _, ev := range recB.all() {
		if ev.Type == "bell.node_down" {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

func TestSilencesSync(t *testing.T) {
	recA, recB := &recorder{}, &recorder{}
	dbA, dbB := newDB(t), newDB(t)

	a := startNode(t, "bell-a", dbA, recA, nil, time.Second)
	addrA := bindAddr(a)
	// seed a silence BEFORE B joins: the join-time snapshot is the only
	// sync that carries direct-to-DB rows, so it must deterministically
	// postdate the insert (under -race the old order raced A's snapshot
	// response against the test body).
	require.NoError(t, dbA.InsertSilence(context.Background(), &store.Silence{
		Match: rule.Match{Source: "mibee-nvr"}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: "night",
	}))
	b := startNode(t, "bell-b", dbB, recB, []string{addrA}, time.Second)

	require.Eventually(t, func() bool {
		return len(a.Members()) == 2 && len(b.Members()) == 2
	}, 5*time.Second, 50*time.Millisecond)

	a.BroadcastSilenceUpsert(store.Silence{
		Match: rule.Match{Source: "prometheus"}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: "via-mesh",
	})
	hasComment := func(db *store.DB, want string) bool {
		s, err := db.ListSilences(context.Background())
		if err != nil {
			return false
		}
		for _, x := range s {
			if x.Comment == want {
				return true
			}
		}
		return false
	}
	require.Eventually(t, func() bool { return hasComment(dbB, "via-mesh") },
		5*time.Second, 50*time.Millisecond, "upsert reaches B")
	require.Eventually(t, func() bool { return hasComment(dbB, "night") },
		5*time.Second, 100*time.Millisecond, "snapshot/startup sync reaches B")

	// join-time snapshot: a fresh node C receives everything
	recC := &recorder{}
	dbC := newDB(t)
	startNode(t, "bell-c", dbC, recC, []string{addrA}, time.Second)
	require.Eventually(t, func() bool {
		return hasComment(dbC, "night")
	}, 6*time.Second, 100*time.Millisecond, "joiner receives snapshot")

	// deletion propagates by content (per-node IDs differ)
	sil, err := dbB.ListSilences(context.Background())
	require.NoError(t, err)
	var viaMesh store.Silence
	found := false
	for _, x := range sil {
		if x.Comment == "via-mesh" {
			viaMesh, found = x, true
		}
	}
	require.True(t, found, "via-mesh present on B before deletion")
	b.BroadcastSilenceDelete(viaMesh)
	require.Eventually(t, func() bool { return !hasComment(dbA, "via-mesh") },
		3*time.Second, 50*time.Millisecond, "deletion reaches A")
}

func TestClaimStateUnit(t *testing.T) {
	n := New(Config{NodeName: "solo"})
	now := time.Now()
	n.applyClaim("k", "other", now.Add(time.Hour))
	assert.False(t, n.CanDeliver("k"))
	n.applyClaim("k", "solo", now.Add(2*time.Hour))
	assert.True(t, n.CanDeliver("k"), "self lease delivers")
	// earlier expiry must not win
	n.applyClaim("k", "other", now.Add(time.Minute))
	assert.True(t, n.CanDeliver("k"), "older lease ignored")
	assert.Equal(t, "solo", n.HolderOf("k"))
}
