package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type haCapture struct {
	mu     sync.Mutex
	paths  []string
	auths  []string
	bodies []map[string]any
}

func haServe(t *testing.T) (*httptest.Server, *haCapture) {
	t.Helper()
	cap := &haCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cap.mu.Lock()
		cap.paths = append(cap.paths, r.URL.Path)
		cap.auths = append(cap.auths, r.Header.Get("Authorization"))
		cap.bodies = append(cap.bodies, body)
		cap.mu.Unlock()
		_, _ = w.Write([]byte(`[]`)) // HA answers with the serviced entity list
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestHomeAssistantSend(t *testing.T) {
	srv, cap := haServe(t)
	ch, err := Build("home_assistant", map[string]string{
		"server": srv.URL, "token": "tkn", "service": "notify.mobile_app_pixel"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 1)
	assert.Equal(t, "/api/services/notify.mobile_app_pixel", cap.paths[0])
	assert.Equal(t, "Bearer tkn", cap.auths[0])
	data, _ := cap.bodies[0]["data"].(map[string]any)
	assert.Equal(t, "error", data["severity"])
	assert.Equal(t, false, data["resolved"])
}

func TestHomeAssistantEmptyService(t *testing.T) {
	srv, _ := haServe(t)
	ch, err := Build("home_assistant", map[string]string{"server": srv.URL, "token": "tkn"})
	require.NoError(t, err, "service is recipient-optional at build")
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestHomeAssistantBuildErrors(t *testing.T) {
	_, err := Build("home_assistant", map[string]string{"token": "tkn"})
	assert.ErrorContains(t, err, `"server"`)
	_, err = Build("home_assistant", map[string]string{"server": "http://h:8123"})
	assert.ErrorContains(t, err, `"token"`)
}

func TestHomeAssistantErrorPassesThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("home_assistant", map[string]string{
		"server": srv.URL, "token": "tkn", "service": "notify.x"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 401")
	assert.NotContains(t, err.Error(), "tkn")
}
