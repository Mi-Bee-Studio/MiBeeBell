package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type dtCapture struct {
	mu        sync.Mutex
	tokenHits int
	paths     []string
	queries   []string
	bodies    []map[string]any
}

func dtSrv(t *testing.T, sendResp func(call int) string) (*httptest.Server, *dtCapture) {
	t.Helper()
	cap := &dtCapture{}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		defer cap.mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/gettoken"):
			cap.tokenHits++
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"TKN","expires_in":7200}`))
		case strings.HasPrefix(r.URL.Path, "/topapi"):
			calls++
			cap.paths = append(cap.paths, r.URL.Path)
			cap.queries = append(cap.queries, r.URL.RawQuery)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			cap.bodies = append(cap.bodies, body)
			_, _ = w.Write([]byte(sendResp(calls)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func dtBuild(t *testing.T, cfg map[string]string) *dingTalkAppChannel {
	t.Helper()
	ch, err := Build("dingtalk_app", cfg)
	require.NoError(t, err)
	dt, ok := ch.(*dingTalkAppChannel)
	require.True(t, ok)
	return dt
}

func TestDingTalkAppSend(t *testing.T) {
	srv, cap := dtSrv(t, func(int) string { return `{"errcode":0}` })
	ch := dtBuild(t, map[string]string{
		"app_key": "k", "secret": "s", "agent_id": "100", "to_user": "u1,u2", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	assert.Contains(t, cap.paths[0], "/topapi/message/corp/asyncsend_v2")
	assert.Contains(t, cap.queries[0], "access_token=TKN")
	assert.Equal(t, "100", cap.bodies[0]["agent_id"])
	assert.Equal(t, "u1,u2", cap.bodies[0]["userid_list"])
	m, _ := cap.bodies[0]["msg"].(map[string]any)
	assert.Equal(t, "text", m["msgtype"])
}

func TestDingTalkAppTokenCached(t *testing.T) {
	srv, cap := dtSrv(t, func(int) string { return `{"errcode":0}` })
	ch := dtBuild(t, map[string]string{
		"app_key": "k", "secret": "s", "agent_id": "100", "to_user": "u1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 1, cap.tokenHits, "the token is cached across sends")
}

func TestDingTalkAppTokenRefreshOnce(t *testing.T) {
	srv, cap := dtSrv(t, func(call int) string {
		if call == 1 {
			return `{"errcode":42001,"errmsg":"access token expired"}`
		}
		return `{"errcode":0}`
	})
	ch := dtBuild(t, map[string]string{
		"app_key": "k", "secret": "s", "agent_id": "100", "to_user": "u1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()), "expired token refreshes once and the retry delivers")
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 2, cap.tokenHits)
}

func TestDingTalkAppEnvelopeErrorPermanent(t *testing.T) {
	srv, _ := dtSrv(t, func(int) string { return `{"errcode":60107,"errmsg":"user not found"}` })
	ch := dtBuild(t, map[string]string{
		"app_key": "k", "secret": "dt-secret-9", "agent_id": "100", "to_user": "u1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
	assert.Contains(t, err.Error(), "60107")
	assert.NotContains(t, err.Error(), "dt-secret-9", "the secret never leaks")
}

func TestDingTalkAppEmptyToUser(t *testing.T) {
	srv, _ := dtSrv(t, func(int) string { return `{"errcode":0}` })
	ch := dtBuild(t, map[string]string{
		"app_key": "k", "secret": "s", "agent_id": "100", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestDingTalkAppBuildErrors(t *testing.T) {
	_, err := Build("dingtalk_app", map[string]string{"secret": "s", "agent_id": "1"})
	assert.ErrorContains(t, err, `"app_key"`)
	_, err = Build("dingtalk_app", map[string]string{"app_key": "k", "agent_id": "1"})
	assert.ErrorContains(t, err, `"secret"`)
	_, err = Build("dingtalk_app", map[string]string{"app_key": "k", "secret": "s"})
	assert.ErrorContains(t, err, `"agent_id"`)
}
