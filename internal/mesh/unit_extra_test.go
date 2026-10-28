package mesh

import (
	"net"
	"testing"
	"time"

	"github.com/hashicorp/memberlist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func netIP(a, b, c, d byte) net.IP { return net.IPv4(a, b, c, d) }

func TestProbeFreeUDPPort(t *testing.T) {
	p, err := probeFreeUDPPort("127.0.0.1")
	require.NoError(t, err)
	assert.Greater(t, p, 0)
	assert.Less(t, p, 65536)

	_, err = probeFreeUDPPort("256.256.256.256")
	require.Error(t, err)
}

func TestStatusAndMembersWithoutStart(t *testing.T) {
	n := New(Config{NodeName: "solo"})
	n.applyClaim("k1", "solo", n.clock().Add(time.Hour))
	n.applyClaim("k2", "other", n.clock().Add(time.Hour))
	n.applyClaim("k3", "other", n.clock().Add(-time.Minute)) // expired
	st := n.Status()
	assert.Equal(t, "solo", st.Node)
	assert.Equal(t, []string{"solo"}, st.Members)
	assert.Equal(t, 2, st.Claims, "two live leases counted")
}

func TestSelfEchoFiltered(t *testing.T) {
	rec := &recorder{}
	n := New(Config{NodeName: "me", Bus: rec, DeathDelay: 10 * time.Millisecond})
	ed := &eventDelegate{n: n}
	mn := &memberlist.Node{Name: "me", Addr: netIP(127, 0, 0, 1)}

	// self join echo: ignored, no state change
	ed.NotifyJoin(mn)
	assert.Empty(t, rec.all())

	// self leave echo: ignored — no dead-man timer for ourselves
	ed.NotifyLeave(mn)
	time.Sleep(60 * time.Millisecond)
	assert.Empty(t, rec.all(), "never emit node_down for self")
	n.Stop()
}

func TestHolderOfExpired(t *testing.T) {
	n := New(Config{NodeName: "n1"})
	n.applyClaim("k", "n2", n.clock().Add(-time.Second))
	assert.Empty(t, n.HolderOf("k"), "expired lease → no holder")
}
