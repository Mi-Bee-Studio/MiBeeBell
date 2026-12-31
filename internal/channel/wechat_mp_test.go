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

type mpCapture struct {
	mu        sync.Mutex
	tokenHits int
	bodies    []map[string]any
	respond   func(call int) (int, string)
}

func mpSrv(t *testing.T, respond func(call int) (int, string)) (*httptest.Server, *mpCapture) {
	t.Helper()
	cap := &mpCapture{respond: respond}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		defer cap.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/cgi-bin/token"):
			cap.tokenHits++
			_, _ = w.Write([]byte(`{"access_token":"TKN","expires_in":7200}`))
		case strings.Contains(r.URL.Path, "/cgi-bin/message/subscribe/send"):
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			cap.bodies = append(cap.bodies, body)
			code, resp := cap.respond(calls)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(resp))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func mpBuild(t *testing.T, cfg map[string]string) *wechatMPChannel {
	t.Helper()
	ch, err := Build("wechat_mp", cfg)
	require.NoError(t, err)
	mp, ok := ch.(*wechatMPChannel)
	require.True(t, ok)
	return mp
}

func TestWeChatMPSend(t *testing.T) {
	srv, cap := mpSrv(t, func(int) (int, string) { return 200, `{"errcode":0}` })
	ch := mpBuild(t, map[string]string{
		"appid": "wx1", "secret": "s", "template_id": "tpl", "touser": "oX1",
		"data": `{"thing1":{"value":"${content}"},"phrase2":{"value":"${severity}"}}`,
		"page": "pages/alerts/alerts", "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	body := cap.bodies[0]
	assert.Equal(t, "oX1", body["touser"])
	assert.Equal(t, "tpl", body["template_id"])
	assert.Equal(t, "pages/alerts/alerts", body["page"])
	data, _ := body["data"].(map[string]any)
	thing, _ := data["thing1"].(map[string]any)
	assert.Contains(t, thing["value"], "cam-1", "${content} substituted from msg()")
	assert.Contains(t, thing["value"], "NVR-01")
	phrase, _ := data["phrase2"].(map[string]any)
	assert.Equal(t, "error", phrase["value"])
}

func TestWeChatMPPageOmitted(t *testing.T) {
	srv, cap := mpSrv(t, func(int) (int, string) { return 200, `{"errcode":0}` })
	ch := mpBuild(t, map[string]string{
		"appid": "wx1", "secret": "s", "template_id": "tpl", "touser": "oX1",
		"data": `{"thing1":{"value":"${content}"}}`, "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	_, hasPage := cap.bodies[0]["page"]
	assert.False(t, hasPage, "page is omitted when unset")
}

func TestWeChatMPTokenRefreshOnce(t *testing.T) {
	srv, cap := mpSrv(t, func(call int) (int, string) {
		if call == 1 {
			return 200, `{"errcode":42001,"errmsg":"access token expired"}`
		}
		return 200, `{"errcode":0}`
	})
	ch := mpBuild(t, map[string]string{
		"appid": "wx1", "secret": "s", "template_id": "tpl", "touser": "oX1",
		"data": `{"thing1":{"value":"${content}"}}`, "api_base": srv.URL})
	require.NoError(t, ch.Send(context.Background(), msg()), "expired token refreshes once and the retry delivers")
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 2, cap.tokenHits)
}

func TestWeChatMPUserRefusedPermanent(t *testing.T) {
	srv, _ := mpSrv(t, func(int) (int, string) {
		return 200, `{"errcode":43101,"errmsg":"user refused"}`
	})
	ch := mpBuild(t, map[string]string{
		"appid": "wx1", "secret": "mp-secret-9", "template_id": "tpl", "touser": "oX1",
		"data": `{"thing1":{"value":"${content}"}}`, "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
	assert.Contains(t, err.Error(), "43101")
	assert.NotContains(t, err.Error(), "mp-secret-9", "the secret never leaks")
}

func TestWeChatMPEmptyTouser(t *testing.T) {
	srv, _ := mpSrv(t, func(int) (int, string) { return 200, `{"errcode":0}` })
	ch := mpBuild(t, map[string]string{
		"appid": "wx1", "secret": "s", "template_id": "tpl",
		"data": `{"thing1":{"value":"${content}"}}`, "api_base": srv.URL})
	err := ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestWeChatMPBuildErrors(t *testing.T) {
	_, err := Build("wechat_mp", map[string]string{"appid": "wx1"})
	assert.ErrorContains(t, err, `"secret"`)
	_, err = Build("wechat_mp", map[string]string{"appid": "wx1", "secret": "s", "template_id": "t"})
	assert.ErrorContains(t, err, `"data"`, "the template field map is mandatory")
	_, err = Build("wechat_mp", map[string]string{
		"appid": "wx1", "secret": "s", "template_id": "t", "data": "not-json"})
	assert.ErrorContains(t, err, "data must be a JSON object")
}
