package feishubot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func post(h *Handler, headers map[string]string, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// larkSign computes the platform's X-Lark-Signature the way a sender does:
// base64(HMAC-SHA256(timestamp+"\n"+nonce+"\n"+body, secret)).
func larkSign(secret, ts, nonce, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + nonce + "\n" + body))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestTextMessage(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {source: "prometheus"}}, rec, "bell-a")

	w := post(h, nil, "/api/ingest/feishu-bot/tok",
		`{"msg_type":"text","content":{"text":"OOM kill\npod api-7d9 重启 3 次"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["code"], "feishu success envelope")
	assert.Equal(t, "success", env["msg"])

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "prometheus", ev.Source)
	assert.Equal(t, "OOM kill", ev.Title)
	assert.Equal(t, "pod api-7d9 重启 3 次", ev.Body)
	assert.Equal(t, "warning", ev.Severity)
	assert.Equal(t, "text", ev.Tags["feishu.msg_type"])
}

func TestPostRichTextExtraction(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	body := `{"msg_type":"post","content":{"post":{"zh_cn":{"title":"发布窗口","content":[` +
		`[{"tag":"text","text":"v0.3.0 上线"},{"tag":"a","text":"变更单","href":"https://example.com/change"},` +
		`{"tag":"at","user_name":"值班"}]` +
		`]}}}}`
	w := post(h, nil, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "发布窗口", ev.Title)
	assert.Contains(t, ev.Body, "v0.3.0 上线")
	assert.Contains(t, ev.Body, "变更单")
	assert.Contains(t, ev.Body, "@值班")
	assert.Equal(t, "feishu-bot", ev.Source, "fallback source when the token has none")
}

func TestInteractiveCardExtraction(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	body := `{"msg_type":"interactive","card":{"header":{"title":{"content":"审批提醒"}},"elements":[` +
		`{"tag":"div","text":{"content":"订单 A-102 待审批"}}]}}`
	w := post(h, nil, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "审批提醒", ev.Title)
	assert.Contains(t, ev.Body, "订单 A-102 待审批")
}

func TestSignVerification(t *testing.T) {
	rec := &recorder{}
	secret := "SECfeishu1"
	h := New(entries{"tok": {secret: secret}}, rec, "bell-a")

	ts := time.Now().UnixMilli()
	body := `{"msg_type":"text","content":{"text":"signed hello"}}`

	// correct sign accepted
	good := map[string]string{
		"X-Lark-Request-Timestamp": tsIntStr(ts),
		"X-Lark-Request-Nonce":     "n-1",
		"X-Lark-Signature":         larkSign(secret, tsIntStr(ts), "n-1", body),
	}
	w := post(h, good, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["code"], "correct sign accepted")
	require.NotNil(t, rec.last())
	n := rec.count()

	// wrong sign → 9498, nothing published
	bad := map[string]string{
		"X-Lark-Request-Timestamp": tsIntStr(ts),
		"X-Lark-Request-Nonce":     "n-1",
		"X-Lark-Signature":         larkSign("other-secret", tsIntStr(ts), "n-1", body),
	}
	w = post(h, bad, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 9498, env["code"])
	assert.Equal(t, n, rec.count(), "rejected posts publish nothing")

	// missing headers with a secret configured → rejected
	w = post(h, nil, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 9498, env["code"])
	assert.Equal(t, n, rec.count(), "rejected posts publish nothing")
}

func TestNoSecretIgnoresSignHeaders(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	w := post(h, nil, "/api/ingest/feishu-bot/tok",
		`{"msg_type":"text","content":{"text":"unsigned entry"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotNil(t, rec.last(), "entries without a secret stay open (documented loose mode)")
}

func TestUnknownToken(t *testing.T) {
	h := New(entries{"tok": {}}, &recorder{}, "bell-a")
	w := post(h, nil, "/api/ingest/feishu-bot/nope", `{"msg_type":"text","content":{"text":"x"}}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// tsIntStr renders a millisecond timestamp the way Feishu senders do
// (seconds are also accepted by the platform; we standardize on ms).
func tsIntStr(ms int64) string {
	return jsonNumber(ms)
}

func jsonNumber(ms int64) string {
	b, _ := json.Marshal(ms)
	return string(b)
}

func TestEdgeCases(t *testing.T) {
	rec := &recorder{}
	h := New(entries{"tok": {}}, rec, "bell-a")

	// GET rejected (transport-level, Bell envelope)
	req := httptest.NewRequest(http.MethodGet, "/api/ingest/feishu-bot/tok", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// bad JSON → platform envelope
	w = post(h, nil, "/api/ingest/feishu-bot/tok", `not json`)
	require.Equal(t, http.StatusOK, w.Code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 900001, env["code"])

	// unsupported msg_type (image carries no text)
	w = post(h, nil, "/api/ingest/feishu-bot/tok", `{"msg_type":"image","content":{"image_key":"img_v2"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 900002, env["code"])

	// empty text
	w = post(h, nil, "/api/ingest/feishu-bot/tok", `{"msg_type":"text","content":{"text":"  "}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 900002, env["code"])
	assert.Nil(t, rec.last())

	// post falls back to en_us when zh_cn is empty; a-node href rides the text
	w = post(h, nil, "/api/ingest/feishu-bot/tok",
		`{"msg_type":"post","content":{"post":{"en_us":{"title":"Deploy window","content":[`+
			`[{"tag":"text","text":"v0.3.0 shipped"},{"tag":"a","text":"changelog","href":"https://example.com/c"},`+
			`{"tag":"at","user_name":"on-call"}]]}}}}`)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "Deploy window", ev.Title, "en_us fallback when zh_cn is empty")
	assert.Contains(t, ev.Body, "changelog")
	assert.Contains(t, ev.Body, "@on-call")

	// seconds-epoch timestamp header (Feishu's historical format) accepted
	secret := "SECfeishu2"
	h2 := New(entries{"tok": {secret: secret}}, rec, "bell-a")
	ts := time.Now().Unix() // SECONDS
	body := `{"msg_type":"text","content":{"text":"seconds-timestamp sign"}}`
	sign := larkSign(secret, strconv.FormatInt(ts, 10), "n-9", body)
	w = post(h2, map[string]string{
		"X-Lark-Request-Timestamp": strconv.FormatInt(ts, 10),
		"X-Lark-Request-Nonce":     "n-9",
		"X-Lark-Signature":         sign,
	}, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 0, env["code"], "seconds-epoch timestamp accepted")

	// unparseable timestamp header → sign rejected
	w = post(h2, map[string]string{
		"X-Lark-Request-Timestamp": "abc",
		"X-Lark-Request-Nonce":     "n-9",
		"X-Lark-Signature":         sign,
	}, "/api/ingest/feishu-bot/tok", body)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.EqualValues(t, 9498, env["code"])
}
