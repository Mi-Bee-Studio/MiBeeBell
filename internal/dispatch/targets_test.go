package dispatch

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cfgCapture records which config each send was made with: a subscriber
// target must reach the channel with its own recipient field laid over the
// channel config ("topic" is this test type's recipient field).
type cfgCapture struct {
	topic string
	fail  bool
}

var cfgSends = struct {
	sync.Mutex
	topics []string
}{}

func (c *cfgCapture) Name() string                    { return "test_cfgcap" }
func (c *cfgCapture) RateLimit() (int, time.Duration) { return 1000, time.Minute }
func (c *cfgCapture) Send(_ context.Context, _ bellapi.RenderedMessage) error {
	if c.fail {
		return errHTTP400
	}
	cfgSends.Lock()
	cfgSends.topics = append(cfgSends.topics, c.topic)
	cfgSends.Unlock()
	return nil
}

func init() {
	channel.Register("test_cfgcap", func(cfg map[string]string) (bellapi.Channel, error) {
		return &cfgCapture{topic: cfg["topic"], fail: cfg["topic"] == "broken"}, nil
	})
	channel.RegisterRecipientKeys("test_cfgcap", "topic")
}

func resetCfgSends() {
	cfgSends.Lock()
	cfgSends.topics = nil
	cfgSends.Unlock()
}

func sentTopics() []string {
	cfgSends.Lock()
	defer cfgSends.Unlock()
	return append([]string(nil), cfgSends.topics...)
}

func seedCfgChannel(t *testing.T, db *store.DB, cfg string) {
	t.Helper()
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "push", Type: "test_cfgcap", ConfigJSON: cfg, Enabled: true,
	}))
}

func deliveriesOf(t *testing.T, db *store.DB, id string, want int) []store.Delivery {
	t.Helper()
	require.Eventually(t, func() bool {
		rows, err := db.ListDeliveries(context.Background(), id, 50)
		return err == nil && len(rows) >= want
	}, 3*time.Second, 10*time.Millisecond)
	rows, err := db.ListDeliveries(context.Background(), id, 50)
	require.NoError(t, err)
	return rows
}

func TestNotifyTargetsAppliesRecipientOverrides(t *testing.T) {
	resetCfgSends()
	db := newTestDB(t)
	seedCfgChannel(t, db, `{"topic":"ops","server":"https://push.example"}`)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.NotifyTargets(context.Background(), n, []Target{
		{Channel: "push"}, // the rule's broadcast
		{Channel: "push", Overrides: map[string]string{"topic": "zhang"}, SubscriptionID: 7},
		{Channel: "push", Overrides: map[string]string{"topic": "li"}, SubscriptionID: 8},
	}, nil)

	rows := deliveriesOf(t, db, n.ID, 3)
	require.Len(t, rows, 3)
	bySub := map[int64]store.Delivery{}
	for _, r := range rows {
		assert.Equal(t, "push", r.ChannelName, "audit names the channel that carried it")
		assert.Equal(t, "sent", r.Status)
		bySub[r.SubscriptionID] = r
	}
	assert.Contains(t, bySub, int64(0))
	assert.Contains(t, bySub, int64(7))
	assert.Contains(t, bySub, int64(8))
	assert.ElementsMatch(t, []string{"ops", "zhang", "li"}, sentTopics(), "each subscriber gets their own topic")
}

// The same physical destination is delivered once per notification: a
// subscriber pointing at the rule's own channel without overrides (or two
// subscribers sharing one address) must not double-send.
func TestNotifyTargetsDedupesIdenticalDestinations(t *testing.T) {
	resetCfgSends()
	db := newTestDB(t)
	seedCfgChannel(t, db, `{"topic":"ops"}`)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.NotifyTargets(context.Background(), n, []Target{
		{Channel: "push"},
		{Channel: "push", SubscriptionID: 3},
		{Channel: "push", Overrides: map[string]string{"topic": "zhang"}, SubscriptionID: 4},
		{Channel: "push", Overrides: map[string]string{"topic": "zhang"}, SubscriptionID: 5},
		{Channel: "push", Overrides: map[string]string{"topic": "ops"}, SubscriptionID: 6},
	}, nil)

	deliveriesOf(t, db, n.ID, 2)
	time.Sleep(50 * time.Millisecond) // a duplicate would land by now
	rows, _ := db.ListDeliveries(context.Background(), n.ID, 50)
	assert.Len(t, rows, 2, "ops (rule) + zhang (first subscriber) only")
	assert.ElementsMatch(t, []string{"ops", "zhang"}, sentTopics())
}

// A subscriber's broken address fails on its own queue: the shared
// channel's health is not marked degraded by it.
func TestSubscriberFailureDoesNotDegradeChannel(t *testing.T) {
	db := newTestDB(t)
	seedCfgChannel(t, db, `{"topic":"ops"}`)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	for i := 0; i < healthFailMax+1; i++ {
		n := notif()
		persistNotif(t, db, n)
		d.NotifyTargets(context.Background(), n, []Target{
			{Channel: "push", Overrides: map[string]string{"topic": "broken"}, SubscriptionID: 9},
		}, nil)
		rows := deliveriesOf(t, db, n.ID, 1)
		assert.Equal(t, "failed", rows[0].Status)
		assert.Equal(t, int64(9), rows[0].SubscriptionID)
	}
	chs, err := db.ListEnabledChannels(context.Background())
	require.NoError(t, err)
	require.Len(t, chs, 1)
	assert.Equal(t, "ok", chs[0].HealthStatus, "the channel itself is healthy")
}

func TestNotifyTargetsRejectsBadTargets(t *testing.T) {
	db := newTestDB(t)
	seedCfgChannel(t, db, `{"topic":"ops"}`)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.NotifyTargets(context.Background(), n, []Target{
		{Channel: "push", Overrides: map[string]string{"server": "https://elsewhere.example"}, SubscriptionID: 1},
		{Channel: "ghost", Overrides: map[string]string{"topic": "x"}, SubscriptionID: 2},
	}, nil)
	rows := deliveriesOf(t, db, n.ID, 2)
	byStatus := map[string]store.Delivery{}
	for _, r := range rows {
		byStatus[r.Status] = r
	}
	require.Contains(t, byStatus, "skipped:bad_target", "a non-recipient override never reaches the channel")
	assert.Equal(t, int64(1), byStatus["skipped:bad_target"].SubscriptionID)
	require.Contains(t, byStatus, "skipped:unknown_channel")
	assert.Equal(t, int64(2), byStatus["skipped:unknown_channel"].SubscriptionID)
}

// Editing the channel (server, token) reaches every subscriber built on
// it: Reload rebuilds the derived instances from the new config.
func TestReloadRebuildsSubscriberTargets(t *testing.T) {
	resetCfgSends()
	db := newTestDB(t)
	seedCfgChannel(t, db, `{"topic":"ops"}`)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	send := func() {
		n := notif()
		persistNotif(t, db, n)
		d.NotifyTargets(context.Background(), n, []Target{
			{Channel: "push", Overrides: map[string]string{"topic": "zhang"}, SubscriptionID: 1},
		}, nil)
		deliveriesOf(t, db, n.ID, 1)
	}
	send()
	d.mu.Lock()
	assert.Len(t, d.derived, 1)
	d.mu.Unlock()

	// the channel is disabled: its subscriber targets go with it
	chs, err := db.ListChannels(context.Background())
	require.NoError(t, err)
	chs[0].Enabled = false
	require.NoError(t, db.UpdateChannel(context.Background(), &chs[0]))
	require.NoError(t, d.Reload(context.Background()))
	d.mu.Lock()
	assert.Empty(t, d.derived, "derived targets of a vanished channel are closed")
	d.mu.Unlock()

	chs[0].Enabled = true
	require.NoError(t, db.UpdateChannel(context.Background(), &chs[0]))
	require.NoError(t, d.Reload(context.Background()))
	send()
	assert.Equal(t, []string{"zhang", "zhang"}, sentTopics())
}

func TestChannelTargets(t *testing.T) {
	assert.Equal(t, []Target{{Channel: "a"}, {Channel: "b"}}, ChannelTargets([]string{"a", "b"}))
	assert.Empty(t, ChannelTargets(nil))
}

func TestTargetKeyIsCanonical(t *testing.T) {
	a := Target{Channel: "c", Overrides: map[string]string{"x": "1", "y": "2"}}
	b := Target{Channel: "c", Overrides: map[string]string{"y": "2", "x": "1"}}
	assert.Equal(t, a.key(), b.key(), "map order does not matter")
	assert.Equal(t, "c", Target{Channel: "c"}.key(), "plain channel keys are the name")
	assert.Equal(t, "c", Target{Channel: "c", Overrides: map[string]string{"x": " "}}.key(), "blank overrides are no overrides")
	assert.NotEqual(t, a.key(), Target{Channel: "c", Overrides: map[string]string{"x": "1"}}.key())
}
