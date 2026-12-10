package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/discovery"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

func newWellKnownMux(t *testing.T, identity *discovery.Identity) *http.ServeMux {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "api.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	h := New(Config{DB: db, Hub: NewHub(64), Password: "x", Identity: identity})
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

// /.well-known/mibee-service (LAN discovery contract): unauthenticated, exact
// four-key payload — service pinned to "bell", id non-empty, and nothing
// beyond the contract leaks (an extra key would be a disclosure regression).
func TestWellKnownService(t *testing.T) {
	mux := newWellKnownMux(t, &discovery.Identity{
		Service: "bell", Name: "书房铃", Ver: "0.2.0-dev", ID: "01936a1e-test",
	})

	req := httptest.NewRequest(http.MethodGet, "/.well-known/mibee-service", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, map[string]any{
		"service": "bell",
		"name":    "书房铃",
		"ver":     "0.2.0-dev",
		"id":      "01936a1e-test",
	}, body, "载荷恰为契约四键，无多余披露")

	// no credentials required — the whole point of the endpoint
	assert.NotContains(t, w.Body.String(), "token")
	assert.NotContains(t, w.Body.String(), "password")
}

// HEAD is allowed (cheap liveness-style probes), other methods rejected.
func TestWellKnownServiceMethodGuard(t *testing.T) {
	mux := newWellKnownMux(t, &discovery.Identity{Service: "bell", Name: "n", Ver: "v", ID: "i"})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/.well-known/mibee-service", nil))
	assert.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/.well-known/mibee-service", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// Nil identity (or empty id) leaves the route unmounted: 404, and the App
// side falls back to its health-fingerprint classification.
func TestWellKnownServiceAbsentWithoutIdentity(t *testing.T) {
	for name, identity := range map[string]*discovery.Identity{
		"nil":   nil,
		"empty": {Service: "bell", Name: "n", Ver: "v", ID: ""},
	} {
		mux := newWellKnownMux(t, identity)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/mibee-service", nil))
		assert.Equal(t, http.StatusNotFound, w.Code, name)
	}
}
