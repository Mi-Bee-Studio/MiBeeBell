package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
)

// newSettingsAPI wires a mux with the settings axes pointed at a temp yaml
// seeded with one provider (secret key) plus unrelated sections + comments.
func newSettingsAPI(t *testing.T) (http.Handler, string, string) {
	t.Helper()
	db, _, _ := newTestAPI(t) // reuse: sqlite db + migration; token unused
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	am := auth.New(hash, "test")
	cfgPath := filepath.Join(t.TempDir(), "bell.yaml")
	seed := `# managed by hand
auth:
  password_hash: "$2a$10$seed"
storage:
  path: "/tmp/x.db"
ai:
  daily_budget: 100
  providers:
    - name: ds
      base_url: https://api.deepseek.com/v1
      api_key: sk-live-secret
      model: deepseek-chat
`
	require.NoError(t, os.WriteFile(cfgPath, []byte(seed), 0o600))
	loaded, err := config.Load(cfgPath)
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: NewHub(8), Password: hash, Auth: am, BaseCfg: &loaded, CfgPath: cfgPath})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var loginResp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &loginResp))
	return mux, loginResp.Token, cfgPath
}

func TestSettingsAI_GetMasksKey(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)
	w, body := get(t, mux, token, "/api/v1/settings/ai")
	require.Equal(t, http.StatusOK, w.Code)
	t.Logf("GET body: %s", w.Body.String())
	providers := body["ai"].(map[string]any)["providers"].([]any)
	p := providers[0].(map[string]any)
	assert.Equal(t, "ds", p["name"])
	assert.Equal(t, "***", p["api_key"])
	assert.NotContains(t, w.Body.String(), "sk-live-secret")
}

func TestSettingsAI_PutKeepIfMasked(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	payload := `{"ai":{"daily_budget":50,"providers":[{"name":"ds","base_url":"https://api.deepseek.com/v1","api_key":"***","model":"deepseek-chat"}]},"enrich":[]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/ai", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "sk-live-secret", "masked key must keep the stored value")
	assert.Contains(t, string(raw), "daily_budget: 50")
	assert.Contains(t, string(raw), "password_hash", "unrelated sections must survive")
	assert.Contains(t, string(raw), "# managed by hand", "comments must survive")
}

func TestSettingsAI_PutValidation(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)
	payload := `{"ai":{"providers":[{"name":"bad","base_url":"ftp://x"}]},"enrich":[]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/ai", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var e map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e))
	assert.Contains(t, e["error"].(map[string]any)["message"], "base_url")
}

func TestSettingsAI_GetWithoutConfigWiring(t *testing.T) {
	_, mux, token := newTestAPI(t)
	w, _ := get(t, mux, token, "/api/v1/settings/ai")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestSettingsAI_PutFillsDefaultsLikeStartup(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	// replace the seeded provider with a fresh one and leave budget/cache at 0:
	// the startup ApplyDefaults would inject 100/600, the settings PUT must too.
	payload := `{"ai":{"providers":[{"name":"x","base_url":"https://x.example/v1","api_key":"sk-2"}]},"enrich":[]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/ai", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "daily_budget: 100")
	assert.Contains(t, string(raw), "cache_ttl_seconds: 600")
}
