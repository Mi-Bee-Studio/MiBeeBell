package wecombot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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

func TestTextMessage(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {source: "grafana-prod"}}, rec, "bell-a")

	w := post(h, "/api/ingest/wecom-bot/tok",
		`{"msgtype":"text","text":{"content":"CPU 92%\nnode-3 持续 5 分钟高于阈值","mentioned_list":["@all"]}}`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["errcode"], "wecom success envelope")
	assert.Equal(t, "ok", env["errmsg"])

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "grafana-prod", ev.Source, "token default_source wins")
	assert.Equal(t, "CPU 92%", ev.Title, "first line is the title")
	assert.Equal(t, "node-3 持续 5 分钟高于阈值", ev.Body)
	assert.Equal(t, "warning", ev.Severity, "no severity in robot payloads — webhook default")
	assert.Equal(t, "text", ev.Tags["wecom.msgtype"])
	assert.Equal(t, "@all", ev.Tags["wecom.mentioned"])
}

func TestMarkdownMessageUsesTokenFallbackSource(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a") // no default_source

	w := post(h, "/api/ingest/wecom-bot/tok",
		`{"msgtype":"markdown","markdown":{"content":"**磁盘告警**\n/data 使用率 95%"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "wecom-bot", ev.Source, "platform name is the fallback source")
	assert.Equal(t, "**磁盘告警**", ev.Title, "markdown markers are kept raw — rendering strips them later")
	assert.Contains(t, ev.Body, "95%")
}

func TestNewsAndTemplateCard(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/wecom-bot/tok",
		`{"msgtype":"news","news":{"articles":[{"title":"巡检完成","description":"0 异常","url":"https://example.com/r"}]}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "巡检完成 — 0 异常", ev.Title)
	assert.Equal(t, "https://example.com/r", ev.Tags["wecom.news_url"])

	w = post(h, "/api/ingest/wecom-bot/tok",
		`{"msgtype":"template_card","template_card":{"title":"值班交接","description":"今晚 20:00 起"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "值班交接", rec.last().Title)
}

func TestUnsupportedMsgtypeAndEmptyContent(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/wecom-bot/tok", `{"msgtype":"image","image":{"base64":"x"}}`)
	require.Equal(t, http.StatusOK, w.Code, "wecom answers HTTP 200 even on errors")
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 40008, env["errcode"])

	w = post(h, "/api/ingest/wecom-bot/tok", `{"msgtype":"text","text":{"content":""}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 40008, env["errcode"])
	assert.Nil(t, rec.last(), "rejected payloads publish nothing")
}

func TestUnknownTokenUsesBellEnvelope(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/wecom-bot/nope", `{"msgtype":"text","text":{"content":"x"}}`)
	assert.Equal(t, http.StatusNotFound, w.Code, "transport-level errors keep the Bell envelope")
	assert.Nil(t, rec.last())
}

func TestBadJSON(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, "/api/ingest/wecom-bot/tok", `not json`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 40001, env["errcode"])
}

func TestGetRejected(t *testing.T) {
	h := New(entries{"tok": {}}, &recorder{}, "bell-a")
	req := httptest.NewRequest(http.MethodGet, "/api/ingest/wecom-bot/tok", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
