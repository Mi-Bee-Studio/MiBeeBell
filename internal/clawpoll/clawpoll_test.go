package clawpoll

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "claw.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func TestSweepOncePersistsSessions(t *testing.T) {
	db := openDB(t)
	var polls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
		case "/v2/getupdates":
			polls.Add(1)
			_, _ = w.Write([]byte(`{"events":[{"id":"e1","openid":"U9","context_token":"CTX9","content":"hi"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "claw-wechat", Type: "clawbot", Enabled: true,
		ConfigJSON: `{"app_id":"A9","secret":"S","api_base":"` + srv.URL + `"}`,
	}))
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "claw-off", Type: "clawbot", Enabled: false,
		ConfigJSON: `{"app_id":"A9","secret":"S","api_base":"` + srv.URL + `"}`,
	}))
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "not-claw", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"http://127.0.0.1:1/x"}`,
	}))

	r := NewRunner(db, slog.Default())
	require.NoError(t, r.SweepOnce(ctx))
	assert.Equal(t, int64(1), polls.Load(), "only the enabled clawbot row is polled")

	tok, err := db.ConsumeClawSession(ctx, "A9", "U9", 24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, "CTX9", tok)

	// default quota applied (no quota hint on the event)
	for i := 1; i < channel.ClawDefaultQuota; i++ {
		_, err := db.ConsumeClawSession(ctx, "A9", "U9", 24*time.Hour)
		require.NoError(t, err)
	}
	_, err = db.ConsumeClawSession(ctx, "A9", "U9", 24*time.Hour)
	require.Error(t, err, "the default quota is ClawDefaultQuota slots")
}

func TestSweepOnceSurvivesBadRows(t *testing.T) {
	db := openDB(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "broken", Type: "clawbot", Enabled: true, ConfigJSON: `{"app_id":"A"}`, // no secret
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
