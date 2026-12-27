package dingtalkbot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recorder struct {
	mu     sync.Mutex
	events []*bellapi.Event
}

func (r *recorder) Publish(ev *bellapi.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recorder) last() *bellapi.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		return nil
	}
	return r.events[len(r.events)-1]
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

// entries is a fixed EntrySource (webhook.Registry satisfies the same
// interface; the fake keeps adapter tests dependency-free).
type entries map[string]struct{ source, secret string }

func (e entries) Entry(token string) (string, string, bool) {
	v, ok := e[token]
	return v.source, v.secret, ok
}

func post(h *Handler, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// dingSign computes the platform's sign parameter the way a sender does:
// HMAC-SHA256 over timestamp+"\n"+secret, base64, URL-escaped.
func dingSign(secret string, ts int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d\n%s", ts, secret)
	return url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func TestTextMessage(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {source: "zabbix"}}, rec, "bell-a")

	w := post(h, "/api/ingest/dingtalk-bot/tok",
		`{"msgtype":"text","text":{"content":"负载过高\nload average 8.2"},"at":{"atMobiles":["13800000000"]}}`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["errcode"], "dingtalk success envelope")
	assert.Equal(t, "ok", env["errmsg"])

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "zabbix", ev.Source)
	assert.Equal(t, "负载过高", ev.Title)
	assert.Equal(t, "load average 8.2", ev.Body)
	assert.Equal(t, "13800000000", ev.Tags["dingtalk.at"])
}

func TestMarkdownCarriesExplicitTitle(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/dingtalk-bot/tok",
		`{"msgtype":"markdown","markdown":{"title":"发布通知","text":"**v0.3.0** 已发布\n含新摄取入口"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "发布通知", ev.Title, "markdown.title is the explicit title")
	assert.Equal(t, "dingtalk-bot", ev.Source, "fallback source when the token has none")
}

func TestSignVerification(t *testing.T) {
	rec := &recorder{}
	secret := "SEC9a8b7c6d"
	h := New(entries{"tok": {secret: secret}}, rec, "bell-a")

	ts := time.Now().UnixMilli()
	target := fmt.Sprintf("/api/ingest/dingtalk-bot/tok?timestamp=%d&sign=%s", ts, dingSign(secret, ts))
	w := post(h, target, `{"msgtype":"text","text":{"content":"signed hello"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["errcode"], "correct sign accepted")
	require.NotNil(t, rec.last())

	n := rec.count()
	// wrong sign → errcode 310000, nothing published
	w = post(h, fmt.Sprintf("/api/ingest/dingtalk-bot/tok?timestamp=%d&sign=bogus", ts),
		`{"msgtype":"text","text":{"content":"forged"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 310000, env["errcode"])
	assert.Equal(t, n, rec.count(), "rejected posts publish nothing")

	// stale timestamp (>60s) → rejected even with a correct signature
	stale := time.Now().Add(-2 * time.Minute).UnixMilli()
	w = post(h, fmt.Sprintf("/api/ingest/dingtalk-bot/tok?timestamp=%d&sign=%s", stale, dingSign(secret, stale)),
		`{"msgtype":"text","text":{"content":"replay"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 310000, env["errcode"], "replayed timestamp rejected")
	assert.Equal(t, n, rec.count(), "rejected posts publish nothing")
}

func TestNoSecretIgnoresSignHeaders(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/dingtalk-bot/tok",
		`{"msgtype":"text","text":{"content":"unsigned entry"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotNil(t, rec.last(), "entries without a secret stay open (documented loose mode)")
}

func TestUnknownToken(t *testing.T) {
	h := New(entries{"tok": {}}, &recorder{}, "bell-a")
	w := post(h, "/api/ingest/dingtalk-bot/nope", `{"msgtype":"text","text":{"content":"x"}}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestEdgeCases(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	// GET rejected (transport-level, Bell envelope)
	req := httptest.NewRequest(http.MethodGet, "/api/ingest/dingtalk-bot/tok", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// bad JSON → platform envelope, nothing published
	w = post(h, "/api/ingest/dingtalk-bot/tok", `not json`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 400004, env["errcode"])

	// unsupported msgtype
	w = post(h, "/api/ingest/dingtalk-bot/tok", `{"msgtype":"feedCard","feedCard":{"items":[]}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 400010, env["errcode"])

	// empty content
	w = post(h, "/api/ingest/dingtalk-bot/tok", `{"msgtype":"text","text":{"content":"  "}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 400010, env["errcode"])
	assert.Nil(t, rec.last())

	// link + actionCard extraction, isAtAll tag
	w = post(h, "/api/ingest/dingtalk-bot/tok",
		`{"msgtype":"link","link":{"title":"发布页","text":"v0.3.0 上线","messageUrl":"https://example.com"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "发布页", ev.Title)
	assert.Equal(t, "https://example.com", ev.Tags["dingtalk.link_url"])

	w = post(h, "/api/ingest/dingtalk-bot/tok",
		`{"msgtype":"actionCard","actionCard":{"title":"一键升级","text":"确认后执行"},"at":{"isAtAll":true}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev = rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "一键升级", ev.Title)
	assert.Equal(t, "true", ev.Tags["dingtalk.at_all"])

	// timestamp that is not a number → sign path rejects
	h2 := New(entries{"tok": {secret: "SEC"}}, rec, "bell-a")
	w = post(h2, "/api/ingest/dingtalk-bot/tok?timestamp=abc&sign=x", `{"msgtype":"text","text":{"content":"y"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 310000, env["errcode"])
}
