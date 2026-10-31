package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// aiStatusMux builds a logged-in mux with the given AI status source
// (mirrors newTestAPIHooks, +AIStatus).
func aiStatusMux(t *testing.T, fn func() pipeline.AIStatusSnapshot) http.Handler {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "ai.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: NewHub(64), Password: hash,
		Auth: auth.New(hash, "test"), AIStatus: fn})
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	return mux
}

// GET /api/v1/ai/status (ADR-032 可发现面): nil source → well-formed empty
// snapshot; wired source → degraded flag + analyzer rows pass through.
func TestAIStatusEndpoint(t *testing.T) {
	mux := aiStatusMux(t, nil)
	w, body := get(t, mux, loginFor(t, mux), "/api/v1/ai/status")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, body["degraded"])

	mux2 := aiStatusMux(t, func() pipeline.AIStatusSnapshot {
		return pipeline.AIStatusSnapshot{
			Degraded: true, BreakerOpen: true, DailyBudget: 100, Tier2Used: 42,
			Analyzers: []pipeline.AnalyzerStatus{{
				Name: "openai_compat/openrouter", Tier: 2, State: "breaker_open",
				ConsecutiveFails: 3, LastReason: "timeout", LastError: "context deadline exceeded",
			}},
		}
	})
	w2, body2 := get(t, mux2, loginFor(t, mux2), "/api/v1/ai/status")
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, true, body2["degraded"])
	assert.Equal(t, true, body2["breaker_open"])
	rows, ok := body2["analyzers"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	row, _ := rows[0].(map[string]any)
	assert.Equal(t, "openai_compat/openrouter", row["name"])
	assert.Equal(t, "breaker_open", row["state"])
	assert.Equal(t, "timeout", row["last_reason"])
}

// ensure the LastErrorAt/LastOKAt pointer fields serialize (nil-safe).
func TestAIStatusTimesSerialize(t *testing.T) {
	when := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	mux := aiStatusMux(t, func() pipeline.AIStatusSnapshot {
		return pipeline.AIStatusSnapshot{Analyzers: []pipeline.AnalyzerStatus{{
			Name: "x", LastErrorAt: &when,
		}}}
	})
	w, body := get(t, mux, loginFor(t, mux), "/api/v1/ai/status")
	require.Equal(t, http.StatusOK, w.Code)
	rows, _ := body["analyzers"].([]any)
	require.Len(t, rows, 1)
	row, _ := rows[0].(map[string]any)
	assert.Contains(t, row, "last_error_at")
}
