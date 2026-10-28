package mesh

import (
	"testing"
	"time"

	"github.com/hashicorp/memberlist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// TestClaimEmptyKey guards the guard: empty dedup keys never claim.
func TestClaimEmptyKey(t *testing.T) {
	n := New(Config{NodeName: "me"})
	n.applyClaim("", "peer", n.clock().Add(time.Hour))
	assert.Empty(t, n.HolderOf(""))
	assert.True(t, n.CanDeliver(""))
	n.Claim("") // no-op, must not panic or broadcast
}

// TestStartFixedPortRoundtrip starts a node on a probed fixed port with an
// unreachable peer (join warn path) and stops it — no timing assumptions.
func TestStartFixedPortJoinFailurePath(t *testing.T) {
	db := newDB(t)
	port, err := probeFreeUDPPort("127.0.0.1")
	require.NoError(t, err)
	if port == 0 {
		t.Skip("no dual-protocol port available")
	}
	n := New(Config{
		BindAddr: "127.0.0.1", NodeName: "lone", BindPort: port,
		Peers: []string{"127.0.0.1:1"}, // nothing listens → join fails
		Bus:   &recorder{}, DB: db, DeathDelay: time.Second,
	})
	require.NoError(t, n.Start())
	assert.Equal(t, []string{"lone"}, n.Members())
	n.Stop()
	n.Stop() // idempotent
}

// TestSnapshotHelpersNoList exercises the not-started guard paths.
func TestSnapshotHelpersNoList(t *testing.T) {
	n := New(Config{NodeName: "me", DB: newDB(t)})
	n.sendSnapshotTo("peer") // list nil → no-op
	n.BroadcastSilenceUpsert(store.Silence{Match: rule.Match{Source: "x"}, Comment: "c"})
	n.BroadcastSilenceDelete(store.Silence{Match: rule.Match{Source: "x"}, Comment: "c"})
	n.deleteSilencesByKey("nope")
	assert.Empty(t, n.HolderOf("anything"))
}

// TestDeadManRejoinCancel: a peer that rejoins within the grace window
// never produces node_down.
func TestDeadManRejoinCancel(t *testing.T) {
	rec := &recorder{}
	n := New(Config{NodeName: "me", Bus: rec, DeathDelay: 200 * time.Millisecond})
	ed := &eventDelegate{n: n}
	peer := peerNode("back-fast")

	ed.NotifyJoin(peer)
	ed.NotifyLeave(peer)
	time.Sleep(80 * time.Millisecond)
	ed.NotifyJoin(peer) // rejoin inside grace → cancels the timer
	time.Sleep(400 * time.Millisecond)

	assert.Empty(t, rec.all(), "no node_down for a peer that came back")
	n.Stop()
}

// TestDeadManFiresOnceAcrossRepeatedLeaves: duplicate SWIM leave events for
// the same peer schedule one timer and emit one alert.
func TestDeadManFiresOnceAcrossRepeatedLeaves(t *testing.T) {
	rec := &recorder{}
	n := New(Config{NodeName: "me", Bus: rec, DeathDelay: 150 * time.Millisecond})
	ed := &eventDelegate{n: n}
	peer := peerNode("flappy")

	ed.NotifyJoin(peer)
	ed.NotifyLeave(peer)
	ed.NotifyLeave(peer) // duplicate while pending → ignored

	require.Eventually(t, func() bool {
		for _, ev := range rec.all() {
			if ev.Type == "bell.node_down" {
				return true
			}
		}
		return false
	}, 3*time.Second, 30*time.Millisecond)

	ed.NotifyLeave(peer) // after fired: new timer but already-down → no dup
	time.Sleep(300 * time.Millisecond)
	downs := 0
	for _, ev := range rec.all() {
		if ev.Type == "bell.node_down" {
			downs++
		}
	}
	assert.Equal(t, 1, downs, "exactly one node_down")

	// recovery then re-death → node_up + second node_down allowed
	ed.NotifyJoin(peer)
	require.Eventually(t, func() bool {
		for _, ev := range rec.all() {
			if ev.Type == "bell.node_up" {
				return true
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond)
	ed.NotifyLeave(peer)
	require.Eventually(t, func() bool {
		d := 0
		for _, ev := range rec.all() {
			if ev.Type == "bell.node_down" {
				d++
			}
		}
		return d == 2
	}, 3*time.Second, 30*time.Millisecond, "second outage alerts again")
	n.Stop()
}

func TestPublishEventShape(t *testing.T) {
	rec := &recorder{}
	n := New(Config{NodeName: "me", Bus: rec})
	n.publish("bell.node_down", "critical", "peer-1", "gone")
	evs := rec.all()
	require.Len(t, evs, 1)
	ev := evs[0]
	assert.Equal(t, "mibee-bell-mesh", ev.Source)
	assert.Equal(t, "peer-1", ev.SourceRef)
	assert.Equal(t, "me", ev.Node)
	assert.Contains(t, ev.DedupKey, "bell.node_down")
	assert.Contains(t, ev.Title, "peer-1")
}

// silenceKey stability across the same content (used for delete matching).
func TestSilenceKeyStable(t *testing.T) {
	a := store.Silence{Match: rule.Match{Source: "x"}, StartsAt: time.UnixMilli(1), EndsAt: time.UnixMilli(2), CronExpr: ""}
	b := store.Silence{Match: rule.Match{Source: "x"}, StartsAt: time.UnixMilli(1), EndsAt: time.UnixMilli(2), CronExpr: ""}
	assert.Equal(t, silenceKey(a), silenceKey(b))
	b.Match.Source = "y"
	assert.NotEqual(t, silenceKey(a), silenceKey(b))
}

func peerNode(name string) *memberlist.Node {
	return &memberlist.Node{Name: name, Addr: netIP(127, 0, 0, 1)}
}
