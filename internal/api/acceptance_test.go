package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/require"
)

func TestSettingsAIRejectsDecisionWithoutModel(t *testing.T) {
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	pipeline.NewRunner(pipeline.Config{})
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "acc.db")})
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Migrate(t.Context()))
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, config.WriteSections(cfgPath, map[string]any{"server": config.Server{Listen: "127.0.0.1:0"}}))
	base := &config.Config{}
	h := New(Config{DB: db, Hub: NewHub(16), Password: hash, Auth: auth.New(hash, "test"), BaseCfg: base, CfgPath: cfgPath})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var login struct{ Token string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &login))

	body := `{"ai":{"daily_budget":100,"decision":{"enabled":true,"embedded":false,"base_url":""},"providers":[]},"enrich":[]}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/ai", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+login.Token)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
