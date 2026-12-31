package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type qqbotCapture struct {
	mu        sync.Mutex
	bodies    []map[string]any
	paths     []string
	auths     []string
	tokenHits int
}

func qqbotSrv(t *testing.T, sendResp string, sendCode int) (*httptest.Server, *qqbotCapture) {
	t.Helper()
	cap := &qqbotCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
			cap.mu.Lock()
			cap.tokenHits++
			cap.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cap.mu.Lock()
		cap.bodies = append(cap.bodies, body)
		cap.paths = append(cap.paths, r.URL.Path)
		cap.auths = append(cap.auths, r.Header.Get("Authorization"))
		cap.mu.Unlock()
		w.WriteHeader(sendCode)
		_, _ = w.Write([]byte(sendResp))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func qqbotBuild(t *testing.T, cfg map[string]string) bellapi.Channel {
	t.Helper()
	ch, err := Build("qqbot", cfg)
	require.NoError(t, err)
	return ch
}

func TestQQBotUserAndGroupPaths(t *testing.T) {
	srv, cap := qqbotSrv(t, `{"err_code":0}`, http.StatusOK)
	user := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, user.Send(context.Background(), msg()))
	group := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "G1", "target": "group", "api_base": srv.URL})
	require.NoError(t, group.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 2)
	assert.Equal(t, "/v2/users/U1/messages", cap.paths[0])
	assert.Equal(t, "/v2/groups/G1/messages", cap.paths[1])
	assert.Equal(t, "QQBot AT", cap.auths[0])
	content, _ := cap.bodies[0]["content"].(string)
	assert.Equal(t, "【错误】cam-1 离线\n\nNVR-01 失联", content, "msg_type=0 content is plain text, not a JSON envelope")
	assert.Equal(t, float64(0), cap.bodies[0]["msg_type"])
}

func TestQQBotTokenCachedAndSeqIncrements(t *testing.T) {
	srv, cap := qqbotSrv(t, `{"err_code":0}`, http.StatusOK)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 1, cap.tokenHits, "the app token is cached across sends")
	require.Len(t, cap.bodies, 2)
	s1, _ := cap.bodies[0]["msg_seq"].(float64)
	s2, _ := cap.bodies[1]["msg_seq"].(float64)
	assert.NotEqual(t, s1, s2, "msg_seq must advance per send")
}

func TestQQBotPermanentEnvelopeErrors(t *testing.T) {
	for _, code := range []int{40034105, 40054013, 40034101, 40054004} {
		srv, _ := qqbotSrv(t, `{"err_code":`+strconv.Itoa(code)+`,"message":"rejected"}`, http.StatusOK)
		ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
		err := ch.Send(context.Background(), msg())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "http 400", "code %d classifies permanent", code)
		assert.Contains(t, err.Error(), strconv.Itoa(code))
		assert.NotContains(t, err.Error(), "S", "the secret never leaks")
	}
}

func TestQQBotRateLimited(t *testing.T) {
	srv, _ := qqbotSrv(t, ``, http.StatusTooManyRequests)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 429")
}

func TestQQBotTokenRefreshOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "expires_in": 7200})
			return
		}
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"err_code":100030,"message":"token expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"err_code":0}`))
	}))
	t.Cleanup(srv.Close)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()), "invalid token refreshes once and the retry delivers")
	assert.Equal(t, int32(2), calls.Load())
}

func TestQQBotTokenRefreshStillFails(t *testing.T) {
	srv, _ := qqbotSrv(t, `{"err_code":100030,"message":"token expired"}`, http.StatusOK)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err, "a second consecutive token failure surfaces")
	assert.Contains(t, err.Error(), "err_code 100030")
}

func TestQQBotExpiresInStringAndNumber(t *testing.T) {
	for _, tok := range []string{
		`{"access_token":"AT","expires_in":"7200"}`,
		`{"access_token":"AT","expires_in":7200}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
				_, _ = w.Write([]byte(tok))
				return
			}
			_, _ = w.Write([]byte(`{"err_code":0}`))
		}))
		t.Cleanup(srv.Close)
		ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
		require.NoError(t, ch.Send(context.Background(), msg()), "expires_in form %s parses", tok)
	}
}

func TestQQBotEmptyOpenid(t *testing.T) {
	srv, _ := qqbotSrv(t, `{"err_code":0}`, http.StatusOK)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestQQBotBuildErrors(t *testing.T) {
	_, err := Build("qqbot", map[string]string{"secret": "S"})
	assert.ErrorContains(t, err, `"app_id"`)
	_, err = Build("qqbot", map[string]string{"app_id": "A"})
	assert.ErrorContains(t, err, `"secret"`)
	_, err = Build("qqbot", map[string]string{"app_id": "A", "secret": "S", "target": "channel"})
	assert.ErrorContains(t, err, "target")
}

func TestQQBotResolvedDelivers(t *testing.T) {
	srv, cap := qqbotSrv(t, `{"err_code":0}`, http.StatusOK)
	ch := qqbotBuild(t, map[string]string{"app_id": "A1", "secret": "S", "openid": "U1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "✅ 已恢复：cam-1 在线", Body: "恢复详情", Severity: bellapi.SeverityError, Resolved: true, Lang: "zh-CN"}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	content, _ := cap.bodies[0]["content"].(string)
	assert.Contains(t, content, "已恢复")
}
