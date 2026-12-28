package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Close must interrupt a long retry backoff instead of blocking shutdown.
func TestCloseInterruptsRetryBackoff(t *testing.T) {
	db := newTestDB(t)
	seedChannel(t, db, "fail1", "test_fail")
	d := New(Config{Store: db, RetryBase: 30 * time.Second})
	require.NoError(t, d.Reload(context.Background()))

	n := notif()
	persistNotif(t, db, n)
	d.Notify(n, []string{"fail1"}, nil)

	require.Eventually(t, func() bool {
		rows, err := db.ListDeliveries(context.Background(), n.ID, 10)
		return err == nil && len(rows) >= 1
	}, 3*time.Second, 10*time.Millisecond)

	start := time.Now()
	done := make(chan struct{})
	go func() { d.Close(); close(done) }()
	select {
	case <-done:
		assert.Less(t, time.Since(start), 2*time.Second, "Close should cancel the retry sleep")
	case <-time.After(3 * time.Second):
		t.Fatal("Close blocked on retry backoff")
	}
}
