package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clawFakeStore is an in-memory clawSessionStore.
type clawFakeStore struct {
	mu       sync.Mutex
	consumed int
	refunded int
	ttl      time.Duration
	token    string
	err      error
}

func (f *clawFakeStore) ConsumeClawSession(_ context.Context, _, _ string, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ttl = ttl
	f.consumed++
	if f.err != nil {
		return "", f.err
	}
	return f.token, nil
}

func (f *clawFakeStore) RefundClawSession(context.Context, string, string) error {
	f.mu.Lock()
	f.refunded++
	f.mu.Unlock()
	return nil
}

// clawSetStore swaps the package session store and restores it after the test.
func clawSetStore(t *testing.T, s clawSessionStore) {
	t.Helper()
	old := clawSessions
	clawSessions = s
	t.Cleanup(func() { clawSessions = old })
}

type clawCapture struct {
	mu     sync.Mutex
	bodies []map[string]any
	auths  []string
}

// clawSrv serves the token + send endpoints and captures send bodies.
func clawSrv(t *testing.T, sendResp string, sendCode int) (*httptest.Server, *clawCapture) {
	t.Helper()
	cap := &clawCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
		case "/v2/users/U1/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			cap.mu.Lock()
			cap.bodies = append(cap.bodies, body)
			cap.auths = append(cap.auths, r.Header.Get("Authorization"))
			cap.mu.Unlock()
			w.WriteHeader(sendCode)
			_, _ = w.Write([]byte(sendResp))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func clawBuild(t *testing.T, cfg map[string]string) bellapi.Channel {
	t.Helper()
	ch, err := Build("clawbot", cfg)
	require.NoError(t, err)
	return ch
}

func TestClawbotSendConsumesSessionAndSends(t *testing.T) {
	srv, cap := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	store := &clawFakeStore{token: "CTX"}
	clawSetStore(t, store)
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))

	store.mu.Lock()
	assert.Equal(t, 1, store.consumed)
	assert.Equal(t, 24*time.Hour, store.ttl, "default TTL is the 24h platform window")
	store.mu.Unlock()

	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	assert.Equal(t, "QQBot AT", cap.auths[0])
	assert.Equal(t, "CTX", cap.bodies[0]["context_token"], "reply is bound to the inbound context")
	content, _ := cap.bodies[0]["content"].(string)
	assert.Contains(t, content, `"content"`, "content is the QQ text JSON envelope")
	seq, _ := cap.bodies[0]["msg_seq"].(float64)
	assert.Greater(t, seq, float64(0))
}

func TestClawbotSeqIncrements(t *testing.T) {
	srv, cap := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	clawSetStore(t, &clawFakeStore{token: "CTX"})
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 2)
	s1, _ := cap.bodies[0]["msg_seq"].(float64)
	s2, _ := cap.bodies[1]["msg_seq"].(float64)
	assert.NotEqual(t, s1, s2, "msg_seq must advance per send")
}

func TestClawbotFailureRefundsQuota(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":0}`, http.StatusInternalServerError)
	store := &clawFakeStore{token: "CTX"}
	clawSetStore(t, store)
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.Error(t, ch.Send(context.Background(), msg()))
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Equal(t, 1, store.refunded, "a failed send must give the reply slot back")
	assert.Equal(t, 1, store.consumed)
}

func TestClawbotEnvelopeErrorIsPermanent(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":40054013,"message":"user refused"}`, http.StatusOK)
	clawSetStore(t, &clawFakeStore{token: "CTX"})
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
	assert.Contains(t, err.Error(), "40054013")
	assert.NotContains(t, err.Error(), "S", "the secret never leaks")
}

func TestClawbotNoSessionIsPermanent(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	store := &clawFakeStore{err: fmt.Errorf("no reply session for this openid -- the user must message the bot first (24h window)")}
	clawSetStore(t, store)
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400: clawbot:", "session problems classify as permanent")
	assert.Contains(t, err.Error(), "must message the bot first")
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Equal(t, 0, store.refunded, "nothing was sent, nothing to refund")
}

func TestClawbotStoreNotWired(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	clawSetStore(t, nil)
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "session store not wired")
}

func TestClawbotEmptyOpenid(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	clawSetStore(t, &clawFakeStore{token: "CTX"})
	ch := clawBuild(t, map[string]string{"app_id": "A1", "secret": "S", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestClawbotBuildErrors(t *testing.T) {
	_, err := Build("clawbot", map[string]string{"app_id": "A1"})
	assert.ErrorContains(t, err, `"secret"`)
	_, err = Build("clawbot", map[string]string{"app_id": "A1", "secret": "S", "session_ttl_hours": "999"})
	assert.ErrorContains(t, err, "session_ttl_hours")
}

func TestClawbotConfiguredTTL(t *testing.T) {
	srv, _ := clawSrv(t, `{"err_code":0}`, http.StatusOK)
	store := &clawFakeStore{token: "CTX"}
	clawSetStore(t, store)
	ch := clawBuild(t, map[string]string{
		"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL, "session_ttl_hours": "48"})
	require.NoError(t, ch.Send(context.Background(), msg()))
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Equal(t, 48*time.Hour, store.ttl)
}

func TestClawPollerInbound(t *testing.T) {
	var mu sync.Mutex
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
		case "/v2/getupdates":
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			mu.Lock()
			defer mu.Unlock()
			_, _ = w.Write([]byte(`{"events":[{"id":"e1","openid":"U1","context_token":"C1","content":"hi","quota":8}],"next_cursor":"e1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	p, err := NewClawPoller(map[string]string{"app_id": "A1", "secret": "S", "api_base": srv.URL})
	require.NoError(t, err)
	evs, err := p.PollInbound(context.Background())
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, "U1", evs[0].OpenID)
	assert.Equal(t, "C1", evs[0].ContextToken)
	assert.Equal(t, 8, evs[0].QuotaHint)
	assert.Equal(t, "e1", p.cursor, "cursor advances to the platform hint")

	_, err = p.PollInbound(context.Background())
	require.NoError(t, err)
	mu.Lock()
	assert.Equal(t, "e1", lastBody["cursor"], "the cursor rides the next poll")
	mu.Unlock()
}

func TestClawPollerEnvelopeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
		default:
			_, _ = w.Write([]byte(`{"err_code":100030,"message":"bad token"}`))
		}
	}))
	t.Cleanup(srv.Close)
	p, err := NewClawPoller(map[string]string{"app_id": "A1", "secret": "S", "api_base": srv.URL})
	require.NoError(t, err)
	_, err = p.PollInbound(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
}

func TestClawPollerSkipsMalformedEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
		default:
			_, _ = w.Write([]byte(`{"events":[{"id":"e1","openid":"U1","content":"no token"},{"id":"e2","context_token":"C","content":"no openid"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	p, err := NewClawPoller(map[string]string{"app_id": "A1", "secret": "S", "api_base": srv.URL})
	require.NoError(t, err)
	evs, err := p.PollInbound(context.Background())
	require.NoError(t, err)
	assert.Empty(t, evs, "events without openid or context_token cannot arm a session")
}

func TestClawPollerBuildErrors(t *testing.T) {
	_, err := NewClawPoller(map[string]string{"app_id": "A1"})
	assert.ErrorContains(t, err, `"secret"`)
}
