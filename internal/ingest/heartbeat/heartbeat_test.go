package heartbeat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/eventbus"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memBus struct{ events []*bellapi.Event }

func (b *memBus) Publish(ev *bellapi.Event) { b.events = append(b.events, ev) }

func setup(t *testing.T) (*Handler, *store.DB, *memBus) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "hb.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))

	reg := webhook.NewRegistry()
	tok := &store.IngestToken{Name: "nvr", Token: "tok-beat-000001", DefaultSource: "mibee-nvr", HeartbeatTimeoutS: 300}
	require.NoError(t, db.InsertIngestToken(context.Background(), tok))
	reg.Add(tok.Token, tok.DefaultSource)

	bus := &memBus{}
	return New(reg, db, bus, "node-1"), db, bus
}

func post(h http.Handler, path string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, path, nil))
	return rr
}

func TestBeatEndpoint(t *testing.T) {
	h, db, bus := setup(t)
	ctx := context.Background()

	rr := post(h, "/api/ingest/heartbeat/tok-beat-000001")
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), `"source":"mibee-nvr"`)
	assert.Contains(t, rr.Body.String(), `"timeout_s":300`)
	assert.Contains(t, rr.Body.String(), `"recovered":false`)
	assert.Empty(t, bus.events, "正常心跳不发事件")
	w, err := db.GetHeartbeatWatch(ctx, 1)
	require.NoError(t, err)
	assert.NotZero(t, w.LastBeatMS, "心跳落库")

	// unknown token → 404 (no oracle: same answer as the webhook endpoint)
	assert.Equal(t, http.StatusNotFound, post(h, "/api/ingest/heartbeat/nope-tok-123").Code)
	// GET → 405
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/api/ingest/heartbeat/tok-beat-000001", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rr2.Code)
}

// A beat after a watchdog alert publishes the paired resolved event.
func TestBeatRecoveryPublishesResolved(t *testing.T) {
	h, db, bus := setup(t)
	ctx := context.Background()

	_, err1 := db.TouchHeartbeat(ctx, 1) // baseline
	require.NoError(t, err1)
	require.NoError(t, db.SetHeartbeatState(ctx, 1, store.HeartbeatAlerted))

	rr := post(h, "/api/ingest/heartbeat/tok-beat-000001")
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), `"recovered":true`)
	require.Len(t, bus.events, 1)
	ev := bus.events[0]
	assert.NotNil(t, ev.ResolvedAt)
	assert.Equal(t, "mibee-nvr/heartbeat.timeout", ev.DedupKey)
}

// Runaway loops get 429 without touching the DB (guards the beat path the
// same way the webhook ingest guards its event path).
func TestBeatRateLimit(t *testing.T) {
	h, _, _ := setup(t)
	limited := false
	for i := 0; i < 60; i++ {
		rr := post(h, "/api/ingest/heartbeat/tok-beat-000001")
		if rr.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	assert.True(t, limited, "30 突发后应限流")
}

// #115: when the bus refuses the paired resolved event, the beat endpoint
// restores the alerted state and answers 503 so the next beat retries —
// the all-clear is never lost while the state says ok.
func TestBeatRecoveryFullBusRestoresAlerted(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: t.TempDir() + "/hb.db"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, db.Migrate(ctx))
	reg := webhook.NewRegistry()
	tok := &store.IngestToken{Name: "nvr", Token: "tok-beat-000001", DefaultSource: "mibee-nvr", HeartbeatTimeoutS: 300}
	require.NoError(t, db.InsertIngestToken(ctx, tok))
	reg.Add(tok.Token, tok.DefaultSource)

	bus := eventbus.New(1)
	require.True(t, bus.TryPublish(&bellapi.Event{ID: "filler"}))
	h := New(reg, db, bus, "node-1")

	_, err = db.TouchHeartbeat(ctx, tok.ID)
	require.NoError(t, err)
	require.NoError(t, db.SetHeartbeatState(ctx, tok.ID, store.HeartbeatAlerted))

	rr := post(h, "/api/ingest/heartbeat/tok-beat-000001")
	require.Equal(t, http.StatusServiceUnavailable, rr.Code)
	w, err := db.GetHeartbeatWatch(ctx, tok.ID)
	require.NoError(t, err)
	assert.Equal(t, store.HeartbeatAlerted, w.State, "refused resolved event keeps alerted state for retry")
}

// #125: WithHook surfaces beat state transitions (ok / recovered) to SSE.
func TestBeatHookStates(t *testing.T) {
	h, db, _ := setup(t)
	var states []string
	h.WithHook(func(source, state string) { states = append(states, source+":"+state) })
	rr := post(h, "/api/ingest/heartbeat/tok-beat-000001")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"mibee-nvr:ok"}, states)
	require.NoError(t, db.SetHeartbeatState(context.Background(), 1, store.HeartbeatAlerted))
	rr = post(h, "/api/ingest/heartbeat/tok-beat-000001")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"mibee-nvr:ok", "mibee-nvr:recovered"}, states)
}
