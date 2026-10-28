package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func newTestAPI(t *testing.T) (*store.DB, http.Handler, string) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "api.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))

	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)

	// a runner registers the built-in processors for /extensions enumeration
	pipeline.NewRunner(pipeline.Config{})

	h := New(Config{DB: db, Hub: NewHub(64), Password: hash, Auth: auth.New(hash, "test")})
	mux := http.NewServeMux()
	h.Register(mux)

	// login → token
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var loginResp struct {
		Token       string `json:"token"`
		StreamToken string `json:"stream_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &loginResp))
	require.NotEmpty(t, loginResp.Token)

	return db, mux, loginResp.Token
}

func get(t *testing.T, h http.Handler, token, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w, body
}

func TestAuthFlow(t *testing.T) {
	_, h, _ := newTestAPI(t)

	// wrong password
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"nope"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// missing/invalid bearer
	w2, _ := get(t, h, "", "/api/v1/notifications")
	assert.Equal(t, http.StatusUnauthorized, w2.Code)
	w3, _ := get(t, h, "garbage", "/api/v1/notifications")
	assert.Equal(t, http.StatusUnauthorized, w3.Code)

	// API token cannot be used as stream token
	req = httptest.NewRequest(http.MethodGet, "/api/stream?token=x", nil)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	assert.Equal(t, http.StatusUnauthorized, w4.Code)
}

func TestEventsAndNotificationsListing(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-nvr", Type: "health.lost",
		Severity: bellapi.SeverityError, Title: "down", DedupKey: "k", FiredAt: now,
	}))

	w, body := get(t, h, token, "/api/v1/events?source=mibee-nvr")
	require.Equal(t, http.StatusOK, w.Code)
	evs := body["events"].([]any)
	require.Len(t, evs, 1)

	w, body = get(t, h, token, "/api/v1/events?source=other")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, body["events"])

	// deliveries require notification_id
	w, _ = get(t, h, token, "/api/v1/deliveries")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRulesCRUD(t *testing.T) {
	_, h, token := newTestAPI(t)

	// create
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rules", strings.NewReader(
		`{"Name":"r1","Match":{"source":"mibee-nvr"},"Channels":["c1"],"CooldownSeconds":120}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code)
	var created rule.Rule
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotZero(t, created.ID)

	// list
	_, body := get(t, h, token, "/api/v1/rules")
	list := body["rules"].([]any)
	require.Len(t, list, 1)

	// update
	req = httptest.NewRequest(http.MethodPut, "/api/v1/rules/1", strings.NewReader(
		`{"Name":"r1b","Match":{"source":"x"},"Channels":["c2"],"CooldownSeconds":60,"Priority":5}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// delete + verify gone
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/rules/1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/rules/1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code, "second delete 404s")
}

func TestChannelsMaskedAndTestEndpoint(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "wecom-ops", Type: "webhook",
		ConfigJSON: `{"url":"http://example.test/hook","secret":"topsecret"}`,
		Enabled:    true,
	}))

	w, body := get(t, h, token, "/api/v1/channels")
	require.Equal(t, http.StatusOK, w.Code)
	chs := body["channels"].([]any)
	require.Len(t, chs, 1)
	cfg := chs[0].(map[string]any)["ConfigJSON"].(string)
	assert.Contains(t, cfg, `"url":"***"`, "url masked")
	assert.Contains(t, cfg, `"secret":"***"`, "secret masked")
	assert.NotContains(t, cfg, "example.test")

	// test endpoint on unknown channel
	w, _ = get(t, h, token, "/api/v1/channels/ghost/test")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestSilencesQuickAndDelete(t *testing.T) {
	_, h, token := newTestAPI(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/silences", strings.NewReader(
		`{"dedup_key":"mibee-nvr/health.lost/cam-1","duration":"1h"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code)

	_, body := get(t, h, token, "/api/v1/silences")
	require.Len(t, body["silences"].([]any), 1)

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/silences/1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}

func TestExtensionsEnumeratesPlugins(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, body := get(t, h, token, "/api/v1/extensions")
	require.Equal(t, http.StatusOK, w.Code)
	types := body["channel_types"].([]any)
	assert.Contains(t, types, "wecom_robot")
	assert.Contains(t, types, "scout")
	procs := body["processors"].([]any)
	assert.Contains(t, procs, "silence")
}

func TestHubPublishReplaySubscribe(t *testing.T) {
	hub := NewHub(8)
	sub, cancel := hub.Subscribe()
	hub.Publish("notification", map[string]string{"id": "n1"})
	hub.Publish("delivery", map[string]string{"id": "d1"})

	replay := hub.Replay(0)
	require.Len(t, replay, 2)
	assert.Equal(t, "notification", replay[0].Kind)

	replay = hub.Replay(1)
	require.Len(t, replay, 1)
	assert.Equal(t, "delivery", replay[0].Kind)

	ev := <-sub
	assert.Equal(t, "n1", firstID(ev.Data))
	assert.Equal(t, "notification", ev.Kind)
	cancel()

	// ring caps at limit
	for i := 0; i < 20; i++ {
		hub.Publish("notification", map[string]int{"seq": i})
	}
	assert.Len(t, hub.Replay(0), 8)
}

func firstID(data []byte) string {
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	if v, ok := m["id"].(string); ok {
		return v
	}
	return ""
}

func TestStreamTokenRefresh(t *testing.T) {
	_, h, token := newTestAPI(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/stream-token", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp["stream_token"])
}
