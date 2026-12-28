package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Concurrent login / password change must be race-free and never 5xx.
func TestConcurrentLoginAndPasswordChange(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				strings.NewReader(`{"password":"pw123"}`))
			req.RemoteAddr = "198.51.100." + string(rune('1'+n)) + ":1234"
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			assert.Less(t, w.Code, 500)
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password",
			strings.NewReader(`{"current_password":"pw123","new_password":"new-pw-12345"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}()
	wg.Wait()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"password":"new-pw-12345"}`))
	req.RemoteAddr = "198.51.100.31:1234"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"password":"pw123"}`))
	req.RemoteAddr = "198.51.100.32:1234"
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// setupPassword must not panic or persist a hash when no auth manager is wired.
func TestSetupPasswordWithoutAuthManager(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "noauth.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, config.WriteSections(cfgPath, map[string]any{
		"server": config.Server{Listen: ":9080"},
	}))
	h := New(Config{DB: db, Hub: NewHub(8), Password: "", Auth: nil,
		BaseCfg: &config.Config{Auth: config.Auth{}}, CfgPath: cfgPath})
	mux := http.NewServeMux()
	h.Register(mux)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"password":"first-run-pw"}`)))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "no_config", body["error"].(map[string]any)["code"])
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "password_hash", "must not persist before auth is ready")
}
