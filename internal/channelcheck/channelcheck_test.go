package channelcheck

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memBus struct{ events []*bellapi.Event }

func (b *memBus) Publish(ev *bellapi.Event) { b.events = append(b.events, ev) }

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "cc.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

// Probe against a live webhook channel: 200 → ok, 500 → fail with error.
func TestProbeLiveWebhook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)

	okRow := store.Channel{Name: "live", Type: "webhook", Enabled: true,
		ConfigJSON: `{"url":"` + srv.URL + `/hook"}`}
	ok, errMsg, _ := Probe(context.Background(), okRow)
	assert.True(t, ok)
	assert.Empty(t, errMsg)

	failRow := store.Channel{Name: "dead", Type: "webhook", Enabled: true,
		ConfigJSON: `{"url":"` + srv.URL + `/fail"}`}
	ok, errMsg, _ = Probe(context.Background(), failRow)
	assert.False(t, ok)
	assert.Contains(t, errMsg, "500")
}

// Flip lifecycle through the store: first failure alerts (existence is
// the baseline), repeat failures stay quiet, recovery pairs resolved,
// and the health column tracks the probes.
func TestRunnerFlipLifecycle(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &memBus{}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	t.Cleanup(fail.Close)
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(okSrv.Close)

	ch := &store.Channel{Name: "probe-me", Type: "webhook", Enabled: true,
		ConfigJSON: `{"url":"` + fail.URL + `"}`}
	require.NoError(t, db.InsertChannel(ctx, ch))

	runner := NewRunner(db, bus, "node-1", slog.Default(), 2*time.Second)
	now := time.Now()
	runner.WithClock(func() time.Time { return now })

	// 1st failure: no baseline → alert
	require.NoError(t, runner.CheckOnce(ctx))
	require.Len(t, bus.events, 1)
	assert.Equal(t, "channel.unhealthy", bus.events[0].Type)
	assert.Equal(t, "mibee-bell", bus.events[0].Source)
	assert.Equal(t, bellapi.SeverityError, bus.events[0].Severity)
	assert.Nil(t, bus.events[0].ResolvedAt)
	key := bus.events[0].DedupKey
	assert.Equal(t, "channel-unhealthy-probe-me", key)

	// repeat failure: still degraded → silent
	require.NoError(t, runner.CheckOnce(ctx))
	assert.Len(t, bus.events, 1, "持续失败不重复告警")

	// fix the channel → recovery pairs on the same dedup key
	require.NoError(t, db.UpdateChannel(ctx, &store.Channel{
		ID: ch.ID, Name: "probe-me", Type: "webhook", Enabled: true,
		ConfigJSON: `{"url":"` + okSrv.URL + `"}`,
	}))
	now = now.Add(time.Minute)
	require.NoError(t, runner.CheckOnce(ctx))
	require.Len(t, bus.events, 2)
	assert.Equal(t, key, bus.events[1].DedupKey)
	require.NotNil(t, bus.events[1].ResolvedAt)

	// healthy steady state: silent
	require.NoError(t, runner.CheckOnce(ctx))
	assert.Len(t, bus.events, 2)

	// health column tracked
	got, err := db.GetChannel(ctx, ch.ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", got.HealthStatus)
}

// Disabled channels are skipped entirely (no probe, no events).
func TestRunnerSkipsDisabled(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &memBus{}
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "off", Type: "webhook", Enabled: false, ConfigJSON: `{}`}))
	runner := NewRunner(db, bus, "n", slog.Default(), time.Second)
	require.NoError(t, runner.CheckOnce(ctx))
	assert.Empty(t, bus.events)
}
