package clawpoll

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pollCapture struct {
	mu     sync.Mutex
	bodies []map[string]any
	auths  []string
}

func (p *pollCapture) add(r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.mu.Lock()
	p.bodies = append(p.bodies, body)
	p.auths = append(p.auths, r.Header.Get("Authorization"))
	p.mu.Unlock()
}

func (p *pollCapture) all() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]map[string]any, len(p.bodies))
	copy(out, p.bodies)
	return out
}

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "claw.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func TestSweepOncePersistsSessionsAndCursor(t *testing.T) {
	db := openDB(t)
	var polls atomic.Int64
	cap := &pollCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/getupdates" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		polls.Add(1)
		cap.add(r)
		_, _ = w.Write([]byte(`{
			"ret": 0,
			"msgs": [{
				"msg_id": 1,
				"from_user_id": "U9",
				"context_token": "CTX9",
				"message_type": 1,
				"message_state": 2,
				"item_list": [{"type": 1, "text_item": {"text": "hi"}}]
			}],
			"get_updates_buf": "cur-1"
		}`))
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "claw-wechat", Type: "clawbot", Enabled: true,
		ConfigJSON: `{"bot_token":"tb-secret","api_base":"` + srv.URL + `","ilink_bot_id":"BOT-A"}`,
	}))
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "claw-off", Type: "clawbot", Enabled: false,
		ConfigJSON: `{"bot_token":"tb-secret","api_base":"` + srv.URL + `"}`,
	}))
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "not-claw", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"http://127.0.0.1:1/x"}`,
	}))

	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(ctx))
	assert.Equal(t, int64(1), polls.Load(), "only the enabled clawbot row is polled")

	reqs := cap.all()
	require.Len(t, reqs, 1)
	assert.Equal(t, "", reqs[0]["get_updates_buf"], "first poll starts with an empty cursor")
	assert.Equal(t, "Bearer tb-secret", cap.auths[0])

	tok, err := db.ConsumeClawSession(ctx, "BOT-A", "U9", 24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, "CTX9", tok)

	// default quota applied (no quota hint on the event)
	for i := 1; i < channel.ClawDefaultQuota; i++ {
		_, err := db.ConsumeClawSession(ctx, "BOT-A", "U9", 24*time.Hour)
		require.NoError(t, err)
	}
	_, err = db.ConsumeClawSession(ctx, "BOT-A", "U9", 24*time.Hour)
	require.Error(t, err, "the default quota is ClawDefaultQuota slots")

	// cursor persisted and sent on the next sweep
	cur, err := db.GetClawCursor(ctx, "BOT-A")
	require.NoError(t, err)
	assert.Equal(t, "cur-1", cur)
	require.NoError(t, r.SweepOnce(ctx))
	reqs = cap.all()
	require.Len(t, reqs, 2)
	assert.Equal(t, "cur-1", reqs[1]["get_updates_buf"], "persisted cursor resumes after restart")
}

func TestSweepOncePausesOneHourOnSessionPaused(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp string
	}{
		{"ret", `{"ret":-14,"errmsg":"paused"}`},
		{"errcode", `{"errcode":-14,"errmsg":"paused"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			var polls atomic.Int64
			var paused atomic.Bool
			paused.Store(true)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				polls.Add(1)
				if paused.Load() {
					_, _ = w.Write([]byte(tc.resp))
					return
				}
				_, _ = w.Write([]byte(`{"ret":0,"msgs":[],"get_updates_buf":"cur-ok"}`))
			}))
			t.Cleanup(srv.Close)
			ctx := context.Background()
			require.NoError(t, db.InsertChannel(ctx, &store.Channel{
				Name: "claw-paused", Type: "clawbot", Enabled: true,
				ConfigJSON: `{"bot_token":"tb","api_base":"` + srv.URL + `","ilink_bot_id":"BOT-P"}`,
			}))
			now := time.Unix(1_700_000_000, 0)
			r := NewRunner(db, slog.Default()).WithClock(func() time.Time { return now })

			require.NoError(t, r.SweepOnce(ctx))
			assert.Equal(t, int64(1), polls.Load())

			// inside the pause window: no polling
			now = now.Add(30 * time.Minute)
			require.NoError(t, r.SweepOnce(ctx))
			assert.Equal(t, int64(1), polls.Load(), "paused bot is not polled")
			now = now.Add(29 * time.Minute)
			require.NoError(t, r.SweepOnce(ctx))
			assert.Equal(t, int64(1), polls.Load(), "still paused at 59m")

			// pause expired: poll resumes
			paused.Store(false)
			now = now.Add(2 * time.Minute)
			require.NoError(t, r.SweepOnce(ctx))
			assert.Equal(t, int64(2), polls.Load(), "resumes after the one-hour pause")
			cur, err := db.GetClawCursor(ctx, "BOT-P")
			require.NoError(t, err)
			assert.Equal(t, "cur-ok", cur)
		})
	}
}

func TestSweepOnceSurvivesBadRows(t *testing.T) {
	db := openDB(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "broken", Type: "clawbot", Enabled: true, ConfigJSON: `{"api_base":"http://127.0.0.1:1"}`, // no bot_token
	}))
	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(context.Background()), "bad rows log, never abort the sweep")
}

func TestSweepOncePrunesStale(t *testing.T) {
	db := openDB(t)
	old := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, db.UpsertClawSession(context.Background(), &store.ClawSession{
		AppID: "A", OpenID: "U", ContextToken: "T", QuotaRemaining: 5, LastInboundAt: old,
	}))
	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(context.Background()))
	_, err := db.ConsumeClawSession(context.Background(), "A", "U", 24*time.Hour)
	require.Error(t, err, "the stale row is pruned by the sweep")
}

func TestRunReturnsOnCancel(t *testing.T) {
	db := openDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		NewRunner(db, nil).Run(ctx, 5*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on ctx cancellation")
	}
}
