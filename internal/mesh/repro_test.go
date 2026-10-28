package mesh

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestFixedPortsNamesRepro reproduces the production two-node setup: fixed bind
// ports, node B joining A's port, sequential starts. Prints what each node
// believes its members are.
func TestFixedPortsNamesRepro(t *testing.T) {
	recA, recB := &recorder{}, &recorder{}
	dbA, dbB := newDB(t), newDB(t)

	a := New(Config{
		BindAddr: "127.0.0.1", NodeName: "bell-a", BindPort: 37946,
		Bus: recA, DB: dbA, DeathDelay: 2 * time.Second,
	})
	require.NoError(t, a.Start())
	t.Cleanup(a.Stop)

	b := New(Config{
		BindAddr: "127.0.0.1", NodeName: "bell-b", BindPort: 37947,
		Peers: []string{"127.0.0.1:37946"}, Bus: recB, DB: dbB,
		DeathDelay: 2 * time.Second,
	})
	require.NoError(t, b.Start())
	t.Cleanup(b.Stop)

	require.Eventually(t, func() bool {
		return len(a.Members()) >= 2 && len(b.Members()) >= 2
	}, 5*time.Second, 50*time.Millisecond)

	fmt.Printf("A members: %v\n", a.Members())
	fmt.Printf("B members: %v\n", b.Members())

	// kill A hard, watch B's dead-man switch with the 2s grace
	require.NoError(t, a.list.Load().Shutdown())
	require.Eventually(t, func() bool {
		for _, ev := range recB.all() {
			if ev.Type == "bell.node_down" {
				fmt.Printf("B got node_down for %s\n", ev.SourceRef)
				return true
			}
		}
		return false
	}, 10*time.Second, 100*time.Millisecond)

	_ = context.Background()
}
