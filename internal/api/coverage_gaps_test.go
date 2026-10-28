package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestAPIHooks builds the mux with MeshStatus/OnReload wired so the hook
// branches are exercised (newTestAPI leaves both nil).
func newTestAPIHooks(t *testing.T, meshFn func() any, onReload func()) http.Handler {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "api.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))

	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	pipeline.NewRunner(pipeline.Config{})

	h := New(Config{DB: db, Hub: NewHub(64), Password: hash,
		Auth: auth.New(hash, "test"), MeshStatus: meshFn, OnReload: onReload})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	return mux
}

func gatewayWrap(h http.Handler) http.Handler { return GatewayAuthMiddleware(h) }

func withTrim(req *http.Request, userid, username, isadmin string) *http.Request {
	req.Header.Set("X-Trim-Userid", userid)
	req.Header.Set("X-Trim-Username", username)
	req.Header.Set("X-Trim-Isadmin", isadmin)
	return req
}

func TestMeshStatusDisabledAndEnabled(t *testing.T) {
	mux := newTestAPIHooks(t, nil, nil)
	w, body := get(t, mux, loginFor(t, mux), "/api/v1/mesh")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, body["enabled"])

	mux2 := newTestAPIHooks(t, func() any { return map[string]any{"enabled": true, "peers": 2} }, nil)
	w2, body2 := get(t, mux2, loginFor(t, mux2), "/api/v1/mesh")
	assert.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, true, body2["enabled"])
}

// loginFor logs in against a mux that newTestAPIHooks built (no token return).
func loginFor(t *testing.T, h http.Handler) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var resp struct {
		Token string `json:"token"`
	}
	require.NoError(t, unmarshalInto(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Token)
	return resp.Token
}

func TestSessionJWTAndGateway(t *testing.T) {
	_, mux, token := newTestAPI(t)

	w, body := get(t, mux, token, "/api/v1/auth/session")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "jwt", body["via"])
	assert.Equal(t, true, body["admin"])

	gw := gatewayWrap(mux)
	req := withTrim(httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil), "1000", "nasadmin", "true")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"via":"gateway"`)
	assert.Contains(t, rec.Body.String(), `"username":"nasadmin"`)
}

func TestAuthedGatewayNonAdminForbidden(t *testing.T) {
	_, mux, _ := newTestAPI(t)
	gw := gatewayWrap(mux)

	req := withTrim(httptest.NewRequest(http.MethodGet, "/api/v1/events", nil), "1001", "kid", "false")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// gateway admin passes without any Bell token
	req2 := withTrim(httptest.NewRequest(http.MethodGet, "/api/v1/events", nil), "1000", "nasadmin", "true")
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
}

func TestAuthedRejectsMissingAndBadToken(t *testing.T) {
	_, mux, _ := newTestAPI(t)

	w, _ := get(t, mux, "", "/api/v1/events")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w2, _ := get(t, mux, "garbage-token", "/api/v1/events")
	assert.Equal(t, http.StatusUnauthorized, w2.Code)
}

func TestStreamTokenEndpoint(t *testing.T) {
	_, mux, token := newTestAPI(t)
	w, body := get(t, mux, token, "/api/v1/auth/stream-token")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, body["stream_token"])
}

func TestParseMS(t *testing.T) {
	assert.Equal(t, int64(0), parseMS(""))
	assert.Equal(t, int64(1720000000000), parseMS("1720000000000"))
	assert.Equal(t, int64(0), parseMS("not-a-number"))
}

func TestReloadHookFires(t *testing.T) {
	called := false
	mux := newTestAPIHooks(t, nil, func() { called = true })
	token := loginFor(t, mux)
	assert.False(t, called)

	// creating a valid rule runs h.reload() → the dispatcher reload hook
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r1","Match":{"source":"mibee-nvr"},"Channels":["c1"],"CooldownSeconds":120}`)
	assert.Equal(t, http.StatusCreated, w.Code)
	assert.True(t, called)
}

func TestNotificationsByIDValidationAndRead(t *testing.T) {
	db, mux, token := newTestAPI(t)

	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/notifications/", token, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/notifications/abc/bogus", token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	nid := seedNotification(t, db, "evt-gap-1")
	w, body := doJSON(t, mux, http.MethodPost, "/api/v1/notifications/"+nid+"/read", token, "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "read", body["status"])
}

func TestEventsByIDFeedback(t *testing.T) {
	db, mux, token := newTestAPI(t)

	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/events/evt-fb-1/like", token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/events/", token, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/events/evt-fb-1/feedback", token, `{bad json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/events/evt-fb-1/feedback", token, `{"action":"nope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	seedNotification(t, db, "evt-fb-1")
	w, body := doJSON(t, mux, http.MethodPost, "/api/v1/events/evt-fb-1/feedback", token, `{"action":"confirm","actor":"admin"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "recorded", body["status"])
}

func TestSettingsAIPutGuardBranches(t *testing.T) {
	// harness without baseCfg → no_config 500
	_, mux, token := newTestAPI(t)
	w, _ := doJSON(t, mux, http.MethodPut, "/api/v1/settings/ai", token, `{"ai":{}}`)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
