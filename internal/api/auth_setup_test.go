package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newFreshAPI builds a handler with NO admin password configured (the
// first-run state) and a writable yaml path, so POST /auth/setup can
// persist the hash.
func newFreshAPI(t *testing.T) (http.Handler, *store.DB) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "setup.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, config.WriteSections(cfgPath, map[string]any{
		"server": config.Server{Listen: ":9080"},
	}))

	mgr := auth.New("", "test") // signing key re-derived once the hash exists
	h := New(Config{DB: db, Hub: NewHub(64), Password: "", Auth: mgr,
		BaseCfg: &config.Config{Auth: config.Auth{}}, CfgPath: cfgPath})
	mux := http.NewServeMux()
	h.Register(mux)
	return mux, db
}

func TestFirstRunPasswordSetup(t *testing.T) {
	mux, _ := newFreshAPI(t)

	// status reports the fresh-install state
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/setup-status", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"needs_setup":true`)

	// login before setup is a clear setup_required, not bad_credentials
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"password":"whatever"}`)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "setup_required")

	// too-short password rejected
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"password":"short"}`)))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// successful setup returns tokens immediately
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"password":"first-run-pw"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Token)

	// the hash persisted to yaml and login now works with it
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"password":"first-run-pw"}`)))
	assert.Equal(t, http.StatusOK, w.Code)

	// status flips, and a second setup is refused
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/setup-status", nil))
	assert.Contains(t, w.Body.String(), `"needs_setup":false`)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"password":"again-pw-123"}`)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "already_configured")
}

func TestSetupRejectedWhenConfigured(t *testing.T) {
	db, mux, token := newTestAPI(t)
	_ = db

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/setup-status", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"needs_setup":false`)

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"password":"another-pw"}`)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	// and the authed surface still guards the change flow
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/password",
		strings.NewReader(`{"current_password":"x","new_password":"yyyyyyyy"}`)))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	_ = token
}
