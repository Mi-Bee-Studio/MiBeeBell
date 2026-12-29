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

type fsCapture struct {
	mu        sync.Mutex
	tokenHits int
	paths     []string
	queries   []string
	auths     []string
	bodies    []map[string]any
}

func fsSrv(t *testing.T, sendResp func(call int) string) (*httptest.Server, *fsCapture) {
	t.Helper()
	cap := &fsCapture{}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		defer cap.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/tenant_access_token"):
			cap.tokenHits++
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"TKN","expire":7200}`))
		case strings.Contains(r.URL.Path, "/im/v1/messages"):
			calls++
			cap.paths = append(cap.paths, r.URL.Path)
			cap.queries = append(cap.queries, r.URL.RawQuery)
			cap.auths = append(cap.auths, r.Header.Get("Authorization"))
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

func fsBuild(t *testing.T, cfg map[string]string) *feishuAppChannel {
	t.Helper()
	ch, err := Build("feishu_app", cfg)
	require.NoError(t, err)
	fs, ok := ch.(*feishuAppChannel)
	require.True(t, ok)
	return fs
}

func TestFeishuAppSend(t *testing.T) {
	srv, cap := fsSrv(t, func(int) string { return `{"code":0}` })
	ch := fsBuild(t, map[string]string{
		"app_id": "a", "secret": "s", "receive_id": "ou_1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	assert.Contains(t, cap.paths[0], "/open-apis/im/v1/messages")
	assert.Equal(t, "receive_id_type=open_id", cap.queries[0], "default receive_id_type")
	assert.Equal(t, "Bearer TKN", cap.auths[0])
	assert.Equal(t, "ou_1", cap.bodies[0]["receive_id"])
	assert.Equal(t, "text", cap.bodies[0]["msg_type"])
	// content is a JSON-encoded string (Feishu double-encodes)
	content, _ := cap.bodies[0]["content"].(string)
	assert.Contains(t, content, `"text"`)
}

func TestFeishuAppRIDTypeValidation(t *testing.T) {
	srv, _ := fsSrv(t, func(int) string { return `{"code":0}` })
	_, err := Build("feishu_app", map[string]string{
		"app_id": "a", "secret": "s", "receive_id_type": "phone", "api_base": srv.URL})
	assert.ErrorContains(t, err, "receive_id_type")
}

func TestFeishuAppTokenRefreshOnce(t *testing.T) {
	srv, cap := fsSrv(t, func(call int) string {
		if call == 1 {
			return `{"code":99991663,"msg":"tenant token invalid"}`
		}
		return `{"code":0}`
	})
	ch := fsBuild(t, map[string]string{
		"app_id": "a", "secret": "s", "receive_id": "ou_1", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()), "expired token refreshes once and the retry delivers")
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 2, cap.tokenHits)
}

func TestFeishuAppEnvelopeErrorPermanent(t *testing.T) {
	srv, _ := fsSrv(t, func(int) string { return `{"code":230002,"msg":"not authorized"}` })
	ch := fsBuild(t, map[string]string{
		"app_id": "a", "secret": "fs-secret-9", "receive_id": "ou_1", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
	assert.Contains(t, err.Error(), "230002")
	assert.NotContains(t, err.Error(), "fs-secret-9", "the secret never leaks")
}

func TestFeishuAppEmptyReceiveID(t *testing.T) {
	srv, _ := fsSrv(t, func(int) string { return `{"code":0}` })
	ch := fsBuild(t, map[string]string{"app_id": "a", "secret": "s", "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestFeishuAppBuildErrors(t *testing.T) {
	_, err := Build("feishu_app", map[string]string{"secret": "s"})
	assert.ErrorContains(t, err, `"app_id"`)
	_, err = Build("feishu_app", map[string]string{"app_id": "a"})
	assert.ErrorContains(t, err, `"secret"`)
}
