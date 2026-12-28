package dispatch

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type dedupCap struct{ fail bool }

var dedupCapState = struct {
	sync.Mutex
	msgs []bellapi.RenderedMessage
}{}

func (c *dedupCap) Name() string                    { return "test_dedupcap" }
func (c *dedupCap) RateLimit() (int, time.Duration) { return 1000, time.Minute }
func (c *dedupCap) Send(_ context.Context, m bellapi.RenderedMessage) error {
	if c.fail {
		return fmt.Errorf("http 400 bad request")
	}
	dedupCapState.Lock()
	dedupCapState.msgs = append(dedupCapState.msgs, m)
	dedupCapState.Unlock()
	return nil
}

func init() {
	channel.Register("test_dedupcap", func(cfg map[string]string) (bellapi.Channel, error) {
		return &dedupCap{fail: cfg["fail"] == "1"}, nil
	})
}

func resetDedupCap() {
	dedupCapState.Lock()
	dedupCapState.msgs = nil
	dedupCapState.Unlock()
}

func dedupCapMsgs() []bellapi.RenderedMessage {
	dedupCapState.Lock()
	defer dedupCapState.Unlock()
	return append([]bellapi.RenderedMessage(nil), dedupCapState.msgs...)
}

// #114: the merged-occurrence count reaches notification rendering (×N) —
// the job carries the first event's count but delivery resolves the freshest
// stored count for the dedup key.
func TestDedupCountReachesRenderedBody(t *testing.T) {
	resetDedupCap()
	db := newTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "cap", Type: "test_dedupcap", ConfigJSON: "{}", Enabled: true,
	}))
	ev := &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-nvr", Type: "health.lost",
		Severity: bellapi.SeverityError, Title: "cam-1 down", Body: "offline",
		DedupKey: "dk", FiredAt: time.Now(), CreatedAt: time.Now(),
	}
	require.NoError(t, db.InsertEvent(ctx, ev))
	// 29 repeats merged behind the first event
	require.NoError(t, db.UpdateEventDedupCount(ctx, "dk", 30))
	n := &store.Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID, Severity: bellapi.SeverityError,
		Title: "【错误】cam-1 离线", Body: "offline", Lang: "zh-CN",
	}
	require.NoError(t, db.InsertNotification(ctx, n))

	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(ctx))
	defer d.Close()
	// job event carries the stale count (0/1) — delivery must still show ×30
	d.NotifyTargets(ctx, n, ChannelTargets([]string{"cap"}), &bellapi.Event{Source: "mibee-nvr", DedupKey: "dk", DedupCount: 0})

	require.Eventually(t, func() bool { return len(dedupCapMsgs()) == 1 }, 3*time.Second, 10*time.Millisecond)
	body := dedupCapMsgs()[0].Body
	assert.Contains(t, body, "×30", "rendered notification carries the merged count")
}

// #114: the dispatcher settles the subscription ledger callback with sent /
// failed terminal outcomes (never reporting a failed delivery as delivered).
func TestDeliveryResultCallbackSentAndFailed(t *testing.T) {
	resetDedupCap()
	db := newTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "ok", Type: "test_dedupcap", ConfigJSON: "{}", Enabled: true,
	}))
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "bad", Type: "test_dedupcap", ConfigJSON: `{"fail":"1"}`, Enabled: true,
	}))
	type result struct {
		nid, outcome string
		sid          int64
	}
	results := make(chan result, 4)
	d := New(Config{Store: db, RetryBase: time.Millisecond, OnDeliveryResult: func(nid string, sid int64, outcome string) {
		results <- result{nid, outcome, sid}
	}})
	require.NoError(t, d.Reload(ctx))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.NotifyTargets(ctx, n, []Target{
		{Channel: "ok", SubscriptionID: 7},
		{Channel: "bad", SubscriptionID: 8},
	}, nil)

	got := map[int64]string{}
	for i := 0; i < 2; i++ {
		select {
		case r := <-results:
			assert.Equal(t, n.ID, r.nid)
			got[r.sid] = r.outcome
		case <-time.After(3 * time.Second):
			t.Fatal("delivery result callback did not fire")
		}
	}
	assert.Equal(t, "sent", got[7])
	assert.Equal(t, "failed", got[8], "permanent failure must settle the ledger as failed")
}
