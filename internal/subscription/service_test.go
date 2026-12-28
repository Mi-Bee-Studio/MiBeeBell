package subscription

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/dispatch"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// summaryCap records what reached which topic ("topic" is this test type's
// recipient field; topic "broken" fails every send).
type summaryCap struct{ topic string }

var capSent = struct {
	sync.Mutex
	msgs   []bellapi.RenderedMessage
	topics []string
}{}

func (c *summaryCap) Name() string                    { return "test_subcap" }
func (c *summaryCap) RateLimit() (int, time.Duration) { return 1000, time.Minute }
func (c *summaryCap) Send(_ context.Context, m bellapi.RenderedMessage) error {
	if c.topic == "broken" {
		return assert.AnError
	}
	capSent.Lock()
	defer capSent.Unlock()
	capSent.msgs = append(capSent.msgs, m)
	capSent.topics = append(capSent.topics, c.topic)
	return nil
}

func init() {
	channel.Register("test_subcap", func(cfg map[string]string) (bellapi.Channel, error) {
		return &summaryCap{topic: cfg["topic"]}, nil
	})
	channel.RegisterRecipientKeys("test_subcap", "topic")
}

func resetCap() {
	capSent.Lock()
	defer capSent.Unlock()
	capSent.msgs, capSent.topics = nil, nil
}

func sent() ([]bellapi.RenderedMessage, []string) {
	capSent.Lock()
	defer capSent.Unlock()
	return append([]bellapi.RenderedMessage(nil), capSent.msgs...), append([]string(nil), capSent.topics...)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func setup(t *testing.T) (*store.DB, *Service, *clock) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "s.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "push", Type: "test_subcap", ConfigJSON: `{"topic":"ops"}`, Enabled: true}))
	clk := &clock{t: at("12:00")}
	disp := dispatch.New(dispatch.Config{
		Store: db, RetryBase: time.Millisecond,
		OnDeliveryResult: func(nid string, sid int64, outcome string) {
			_ = db.UpdateRecipientOutcome(context.Background(), nid, sid, outcome)
		},
	})
	require.NoError(t, disp.Reload(context.Background()))
	t.Cleanup(disp.Close)
	svc := New(Config{DB: db, Location: cst, Lang: "zh-CN", Clock: clk.now, Dispatcher: disp})
	resetCap()
	return db, svc, clk
}

func addSub(t *testing.T, db *store.DB, s store.Subscription) store.Subscription {
	t.Helper()
	s.ID = 0
	require.NoError(t, db.InsertSubscription(context.Background(), &s))
	return s
}

func notify(t *testing.T, db *store.DB, ev *bellapi.Event, created time.Time) *store.Notification {
	t.Helper()
	ctx := context.Background()
	if ev.ID == "" {
		ev.ID = bellapi.NewEventID()
	}
	ev.FiredAt, ev.CreatedAt = created, created
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &store.Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: ev.Severity, Title: ev.Title,
		Source: ev.Source, Resolved: ev.IsResolved(), CreatedAt: created}
	require.NoError(t, db.InsertNotification(ctx, n))
	return n
}

func ledger(t *testing.T, db *store.DB, notificationID string) map[int64]string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT subscription_id, outcome FROM notification_recipients WHERE notification_id = ?`, notificationID)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var o string
		require.NoError(t, rows.Scan(&id, &o))
		out[id] = o
	}
	return out
}

func TestExpandFansOutAndRecordsLedger(t *testing.T) {
	db, svc, _ := setup(t)
	zhang := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Overrides = "张三", "", map[string]string{"topic": "zhang"}
	}))
	night := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours = "夜班", "11:00-13:00" // quiet right now (12:00)
	}))
	addSub(t, db, sub(func(s *store.Subscription) { s.Name, s.Match = "别的源", rule.Match{Source: "steward"} }))
	require.NoError(t, svc.Reload(context.Background()))

	ev := &bellapi.Event{Source: "nvr", Type: "health.lost", Severity: "warning", Title: "cam-1 离线", DedupKey: "k"}
	n := notify(t, db, ev, at("12:00"))
	targets := svc.Expand(context.Background(), n, ev)

	require.Len(t, targets, 1)
	assert.Equal(t, dispatch.Target{Channel: "push", Overrides: map[string]string{"topic": "zhang"}, SubscriptionID: zhang.ID}, targets[0])
	assert.Equal(t, map[int64]string{zhang.ID: store.RecipientQueued, night.ID: store.RecipientHeld}, ledger(t, db, n.ID),
		"immediate delivery starts queued (settled by dispatcher); the non-matching subscription leaves no trace")

	assert.Nil(t, svc.Expand(context.Background(), nil, ev))
	assert.Nil(t, svc.Expand(context.Background(), n, nil))
}

func TestExpandWithoutSubscriptions(t *testing.T) {
	db, svc, _ := setup(t)
	require.NoError(t, svc.Reload(context.Background()))
	ev := &bellapi.Event{Source: "nvr", Severity: "error", Title: "x", DedupKey: "k"}
	assert.Nil(t, svc.Expand(context.Background(), notify(t, db, ev, at("12:00")), ev))
}

// A recovery whose sender trimmed the tags still reaches the subscriber who
// got the alarm: the alarm is looked up by dedup key.
func TestExpandRecoveryFollowsItsAlarm(t *testing.T) {
	db, svc, _ := setup(t)
	lab := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Match = "lab", "", rule.Match{Tags: map[string]string{"zone": "lab"}}
	}))
	require.NoError(t, svc.Reload(context.Background()))

	fire := &bellapi.Event{Source: "nvr", Severity: "error", Title: "温度高", DedupKey: "k-lab", Tags: map[string]string{"zone": "lab"}}
	notify(t, db, fire, at("11:00"))
	rt := at("12:00")
	rec := &bellapi.Event{Source: "nvr", Severity: "info", Title: "温度高", DedupKey: "k-lab", ResolvedAt: &rt}
	n := notify(t, db, rec, at("12:00"))

	targets := svc.Expand(context.Background(), n, rec)
	require.Len(t, targets, 1)
	assert.Equal(t, lab.ID, targets[0].SubscriptionID)
}

func TestFlushSendsSummaryWhenWindowEnds(t *testing.T) {
	db, svc, clk := setup(t)
	night := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Overrides = "夜班", "23:00-07:00", map[string]string{"topic": "night"}
	}))
	require.NoError(t, svc.Reload(context.Background()))

	clk.set(at("02:00"))
	var firstHeld *store.Notification
	for i, sev := range []string{"error", "warning"} {
		ev := &bellapi.Event{Source: "nvr", Severity: sev, Title: []string{"NVR 离线", "磁盘 85%"}[i], DedupKey: sev}
		n := notify(t, db, ev, at("02:00"))
		if firstHeld == nil {
			firstHeld = n
		}
		assert.Empty(t, svc.Expand(context.Background(), n, ev), "held, not delivered")
	}

	require.NoError(t, svc.Flush(context.Background()))
	msgs, _ := sent()
	assert.Empty(t, msgs, "still inside the window")

	clk.set(at("07:01"))
	require.NoError(t, svc.Flush(context.Background()))
	msgs, topics := sent()
	require.Len(t, msgs, 1)
	assert.Equal(t, []string{"night"}, topics, "the summary goes to the subscriber's own address")
	assert.Equal(t, "🌙 免打扰汇总（23:00–07:00）：2 条", msgs[0].Title)
	assert.Contains(t, msgs[0].Body, "NVR 离线")
	assert.Equal(t, bellapi.SeverityError, msgs[0].Severity)

	// The summary went through the dispatcher: an audited delivery row
	// carries the subscription id and the subscriber destination.
	rows, err := db.ListDeliveries(context.Background(), firstHeld.ID, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows, "summary delivery is audited by the dispatcher")
	assert.Equal(t, "sent", rows[0].Status)
	assert.Equal(t, night.ID, rows[0].SubscriptionID)

	ids, err := db.SubscriptionsWithHeld(context.Background())
	require.NoError(t, err)
	assert.Empty(t, ids, "flushed")
	require.NoError(t, svc.Flush(context.Background()))
	msgs, _ = sent()
	assert.Len(t, msgs, 1, "a summary goes out once")
	_ = night
}

func TestFlushRetriesThenDiscardsUndeliverable(t *testing.T) {
	db, svc, clk := setup(t)
	addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Overrides = "坏地址", "23:00-07:00", map[string]string{"topic": "broken"}
	}))
	require.NoError(t, svc.Reload(context.Background()))
	clk.set(at("02:00"))
	ev := &bellapi.Event{Source: "nvr", Severity: "error", Title: "x", DedupKey: "k"}
	svc.Expand(context.Background(), notify(t, db, ev, at("02:00")), ev)

	clk.set(at("08:00"))
	require.NoError(t, svc.Flush(context.Background()))
	ids, _ := db.SubscriptionsWithHeld(context.Background())
	assert.Len(t, ids, 1, "a failed send keeps the items for the next sweep")

	clk.set(at("08:00").Add(heldMaxAge)) // outside the window, past the max age
	require.NoError(t, svc.Flush(context.Background()))
	ids, _ = db.SubscriptionsWithHeld(context.Background())
	assert.Empty(t, ids, "given up after the max age")
}

func TestFlushDiscardsForDisabledOrDeletedSubscription(t *testing.T) {
	db, svc, clk := setup(t)
	s := addSub(t, db, sub(func(s *store.Subscription) { s.Name, s.QuietHours = "停用", "23:00-07:00" }))
	require.NoError(t, svc.Reload(context.Background()))
	clk.set(at("02:00"))
	ev := &bellapi.Event{Source: "nvr", Severity: "warning", Title: "x", DedupKey: "k"}
	svc.Expand(context.Background(), notify(t, db, ev, at("02:00")), ev)

	s.Enabled = false
	require.NoError(t, db.UpdateSubscription(context.Background(), &s))
	require.NoError(t, svc.Reload(context.Background()))
	require.NoError(t, svc.Flush(context.Background()), "inside the window too: a disabled subscription owes nothing")
	msgs, _ := sent()
	assert.Empty(t, msgs)
	ids, _ := db.SubscriptionsWithHeld(context.Background())
	assert.Empty(t, ids)
}

func TestFlushLeavesSummaryToMeshPeer(t *testing.T) {
	db, svc, clk := setup(t)
	addSub(t, db, sub(func(s *store.Subscription) { s.Name, s.QuietHours = "集群", "23:00-07:00" }))
	require.NoError(t, svc.Reload(context.Background()))
	clk.set(at("02:00"))
	ev := &bellapi.Event{Source: "nvr", Severity: "error", Title: "x", DedupKey: "k"}
	svc.Expand(context.Background(), notify(t, db, ev, at("02:00")), ev)

	var claimed []string
	svc.SetClaimGate(func(string) bool { return false }, func(k string) { claimed = append(claimed, k) })
	clk.set(at("07:05"))
	require.NoError(t, svc.Flush(context.Background()))
	msgs, _ := sent()
	assert.Empty(t, msgs, "the peer holding the lease sends it")
	ids, _ := db.SubscriptionsWithHeld(context.Background())
	assert.Empty(t, ids, "marked done locally")
	assert.Empty(t, claimed)

	// this node holds the lease: it sends and publishes the claim
	svc.SetClaimGate(func(string) bool { return true }, func(k string) { claimed = append(claimed, k) })
	clk.set(at("02:00").Add(24 * time.Hour))
	ev2 := &bellapi.Event{Source: "nvr", Severity: "error", Title: "y", DedupKey: "k2"}
	svc.Expand(context.Background(), notify(t, db, ev2, clk.now()), ev2)
	clk.set(at("07:05").Add(24 * time.Hour))
	require.NoError(t, svc.Flush(context.Background()))
	msgs, _ = sent()
	assert.Len(t, msgs, 1)
	require.Len(t, claimed, 1)
	assert.Equal(t, "quiet-summary/集群/2026-11-10/23:00-07:00", claimed[0])
}

func TestBuildTarget(t *testing.T) {
	db, _, _ := setup(t)
	ch, err := BuildTarget(context.Background(), db, store.Subscription{Channel: "push", Overrides: map[string]string{"topic": "me"}})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t"}))
	_, topics := sent()
	assert.Equal(t, []string{"me"}, topics)

	_, err = BuildTarget(context.Background(), db, store.Subscription{Channel: "ghost"})
	require.ErrorContains(t, err, "not found")
	_, err = BuildTarget(context.Background(), db, store.Subscription{Channel: "push", Overrides: map[string]string{"server": "x"}})
	require.Error(t, err, "non-recipient overrides are refused")

	chs, err := db.ListChannels(context.Background())
	require.NoError(t, err)
	chs[0].Enabled = false
	require.NoError(t, db.UpdateChannel(context.Background(), &chs[0]))
	_, err = BuildTarget(context.Background(), db, store.Subscription{Channel: "push"})
	require.ErrorContains(t, err, "disabled")
}

func TestRunStopsWithContext(t *testing.T) {
	_, svc, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx, 5*time.Millisecond); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop")
	}
}
