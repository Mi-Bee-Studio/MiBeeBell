package heartbeat

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/eventbus"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "hb.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

type memBus struct{ events []*bellapi.Event }

func (b *memBus) Publish(ev *bellapi.Event) { b.events = append(b.events, ev) }

func mkToken(t *testing.T, db *store.DB, source string, timeoutS int) *store.IngestToken {
	t.Helper()
	tok := &store.IngestToken{Name: source, Token: "tok-hb-" + source, DefaultSource: source, HeartbeatTimeoutS: timeoutS}
	require.NoError(t, db.InsertIngestToken(context.Background(), tok))
	return tok
}

// Pure decision matrix: only ok+baselined+past-timeout alerts.
func TestShouldAlert(t *testing.T) {
	base := store.HeartbeatWatch{State: store.HeartbeatOK, TimeoutS: 300, LastBeatMS: 1_000_000}
	now := int64(1_000_000 + 300_000) // exactly at the threshold

	assert.False(t, ShouldAlert(base, now), "超时边界：未严格超过不告警")
	assert.True(t, ShouldAlert(base, now+1), "超过阈值即告警")

	noBaseline := base
	noBaseline.LastBeatMS = 0
	assert.False(t, ShouldAlert(noBaseline, now+999_999), "从未心跳（无基线）不告警")

	alerted := base
	alerted.State = store.HeartbeatAlerted
	assert.False(t, ShouldAlert(alerted, now+999_999), "已告警状态不重复告警")
}

// The timeout and resolved halves share the dedup key and only the
// resolved half carries ResolvedAt (pairing contract, docs/api.md §1).
func TestEventPairing(t *testing.T) {
	w := store.HeartbeatWatch{Source: "mibee-nvr", Name: "nvr", TimeoutS: 300, LastBeatMS: 1_000_000}
	now := time.UnixMilli(1_400_000)

	to := TimeoutEvent(w, now, "node-1")
	assert.Equal(t, "heartbeat.timeout", to.Type)
	assert.Equal(t, bellapi.SeverityError, to.Severity, "error 级穿透视责规则无关的 persist_filter")
	assert.Equal(t, DedupKey("mibee-nvr"), to.DedupKey)
	assert.Nil(t, to.ResolvedAt)
	assert.Equal(t, "mibee-nvr", to.Source, "事件走源的团队规则")
	assert.NotEmpty(t, to.Title)

	rs := ResolvedEvent(w, now, "node-1")
	assert.Equal(t, to.DedupKey, rs.DedupKey, "故障↔恢复同 dedup key")
	require.NotNil(t, rs.ResolvedAt)
	assert.NotEqual(t, to.ID, rs.ID)
}

// End to end through the store: beat → timeout alert (exactly once across
// scans) → recovering beat publishes resolved via the runner/handler split.
func TestRunnerLifecycle(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &memBus{}
	log := slog.Default()

	mon := mkToken(t, db, "mibee-nvr", 300)
	mkToken(t, db, "misc", 0) // unmonitored control

	clock := time.UnixMilli(1_000_000)
	runner := NewRunner(db, bus, "node-1", log).WithClock(func() time.Time { return clock })

	// no baseline: nothing fires however long we wait
	clock = time.UnixMilli(50_000_000)
	require.NoError(t, runner.ScanOnce(ctx))
	assert.Empty(t, bus.events, "从未心跳不告警")

	// beat, then cross the timeout. TouchHeartbeat stamps the REAL wall
	// clock, so the fake clock derives from the stored last-beat value.
	_, err := db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	w0, err := db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	clock = time.UnixMilli(w0.LastBeatMS + 301_000)
	require.NoError(t, runner.ScanOnce(ctx))
	require.Len(t, bus.events, 1)
	assert.Equal(t, "heartbeat.timeout", bus.events[0].Type)

	// subsequent scans stay silent (one event per outage)
	require.NoError(t, runner.ScanOnce(ctx))
	require.NoError(t, runner.ScanOnce(ctx))
	assert.Len(t, bus.events, 1)

	// recovery beat → resolved with the same dedup key
	rec, err := db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	require.True(t, rec)
	w, err := db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	bus.Publish(ResolvedEvent(*w, clock, "node-1"))
	require.Len(t, bus.events, 2)
	assert.Equal(t, bus.events[0].DedupKey, bus.events[1].DedupKey)
	require.NotNil(t, bus.events[1].ResolvedAt)

	// state reset: the next outage alerts again (new outage, new event)
	clock = clock.Add(400 * time.Second)
	require.NoError(t, runner.ScanOnce(ctx))
	assert.Len(t, bus.events, 3, "恢复后的新一轮超时再次告警")
}

// #115: a full bounded bus refuses the timeout event — the watchdog must
// leave the watch un-alerted so the next scan retries instead of losing it.
func TestRunnerFullBusKeepsWatchOK(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := eventbus.New(1)
	require.True(t, bus.TryPublish(&bellapi.Event{ID: "filler"}))

	mon := mkToken(t, db, "mibee-nvr", 300)
	_, err := db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	w0, err := db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	clock := time.UnixMilli(w0.LastBeatMS + 301_000)
	runner := NewRunner(db, bus, "node-1", slog.Default()).WithClock(func() time.Time { return clock })

	require.NoError(t, runner.ScanOnce(ctx))
	w, err := db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	assert.Equal(t, store.HeartbeatOK, w.State, "refused publish must not flip state to alerted")

	// free one slot, next scan publishes and commits the alerted state
	got := make(chan *bellapi.Event, 1)
	cctx, cancel := context.WithCancel(ctx)
	go bus.Consume(cctx, func(ev *bellapi.Event) {
		select {
		case got <- ev:
		default:
		}
	})
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("drain did not receive filler")
	}
	cancel()
	require.NoError(t, runner.ScanOnce(ctx))
	w, err = db.GetHeartbeatWatch(ctx, mon.ID)
	require.NoError(t, err)
	assert.Equal(t, store.HeartbeatAlerted, w.State)
}
