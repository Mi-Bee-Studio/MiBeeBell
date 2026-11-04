package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newQueryAPI wires the handler with a stubbed AIQuery fn (nil = no L2).
func newQueryAPI(t *testing.T, fn func(ctx context.Context, q string, sources []string) (ai.QueryFilter, error)) (*store.DB, http.Handler, string) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: t.TempDir() + "/q.db"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, _ := config.HashPassword("pw123")
	h := New(Config{DB: db, Hub: NewHub(64), Password: hash,
		Auth: auth.New(hash, "test"), AIQuery: fn})
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var lr struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &lr))
	require.NotEmpty(t, lr.Token)
	return db, mux, lr.Token
}

func TestAIQueryFiltersRows(t *testing.T) {
	db, mux, token := newQueryAPI(t,
		func(_ context.Context, q string, sources []string) (ai.QueryFilter, error) {
			assert.Equal(t, "昨天的严重告警", q)
			assert.Contains(t, sources, "mibee-nvr", "vocabulary carries the seeded sources")
			return ai.QueryFilter{Severity: "critical", SinceHours: 24}, nil
		})
	ctx := context.Background()
	now := time.Now()
	ins := func(id, sev string, at time.Time) {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: "e" + id, Source: "mibee-nvr", Type: "t", Severity: sev,
			Title: "t", Body: "b", DedupKey: "dk-" + id, FiredAt: at, CreatedAt: at,
		}))
		require.NoError(t, db.InsertNotification(ctx, &store.Notification{ID: id, EventID: "e" + id,
			Severity: sev, Title: "t " + id, Body: "b", CreatedAt: at, Source: "mibee-nvr"}))
	}
	ins("new-crit", "critical", now)
	ins("old-crit", "critical", now.Add(-48*time.Hour)) // outside 24h → excluded
	ins("new-warn", "warning", now)                     // wrong severity → excluded

	w, body := doJSON(t, mux, http.MethodPost, "/api/v1/ai/query", token, `{"q":"昨天的严重告警"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, float64(1), body["total"])
	rows := body["notifications"].([]any)
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	assert.Equal(t, "new-crit", row["ID"])
	f := body["filter"].(map[string]any)
	assert.Equal(t, "critical", f["severity"])
}

func TestAIQueryNoL2Configured(t *testing.T) {
	db, mux, token := newQueryAPI(t, nil)
	_ = db
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/ai/query", token, `{"q":"x"}`)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestAIQueryEmptyQ(t *testing.T) {
	_, mux, token := newQueryAPI(t, func(context.Context, string, []string) (ai.QueryFilter, error) {
		return ai.QueryFilter{}, nil
	})
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/ai/query", token, `{"q":"  "}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAIQueryProviderFailure(t *testing.T) {
	_, mux, token := newQueryAPI(t, func(context.Context, string, []string) (ai.QueryFilter, error) {
		return ai.QueryFilter{}, context.DeadlineExceeded
	})
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/ai/query", token, `{"q":"x"}`)
	assert.Equal(t, http.StatusBadGateway, w.Code)
}
