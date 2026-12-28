package hook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/protocol"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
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

// newHook builds a handler over a registry seeded with two tokens:
// tok-all (every protocol, source "mysrc") and tok-web (webhook only).
func newHook(t *testing.T) (*Handler, *recorder) {
	t.Helper()
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-all", webhook.Entry{Source: "mysrc", Protocols: protocol.All})
	reg.AddFullEntry("tok-web", webhook.Entry{Source: "webonly", Protocols: []string{protocol.Webhook}})
	rec := &recorder{}
	return New(reg, rec, "bell-a"), rec
}

func hookReq(h *Handler, method, target, body string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func bodyMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	out := map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func TestBellEnvelopeDetectedFirst(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"type":"device_lost","severity":"error","title":"客厅摄像头离线","body":"NVR-01 失联","source_ref":"cam-1"}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.NotEmpty(t, bodyMap(t, w)["event_id"])
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "mysrc", ev.Source, "token-bound source wins")
	assert.Equal(t, "device_lost", ev.Type)
}

func TestBareTitleIsBellEnvelope(t *testing.T) {
	h, _ := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"title":"just a title"}`)
	require.Equal(t, http.StatusAccepted, w.Code)
}

func TestAlertmanagerShape(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"status":"firing","groupKey":"g1","alerts":[{"status":"firing","labels":{"alertname":"HighCPU","severity":"critical"}}]}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	ids, ok := bodyMap(t, w)["event_ids"].([]any)
	require.True(t, ok, "AM groups answer event_ids")
	require.Len(t, ids, 1)
	assert.Equal(t, "prometheus", rec.last().Source, "AM keeps its baked source")
}

func TestGrafanaVsAlertmanager(t *testing.T) {
	h, rec := newHook(t)
	// Grafana: alerts[] + ruleId (grafana-unique field)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"receiver":"r","status":"firing","ruleId":7,"ruleTitle":"High memory","alerts":[{"status":"firing"}]}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "grafana", rec.last().Source)
	// Alertmanager: alerts[] without grafana-unique fields
	w = hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"receiver":"r","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"X"}}]}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "prometheus", rec.last().Source)
}

func TestPagerDutyResponseShape(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"routing_key":"rk","dedup_key":"db-90","event_action":"trigger","payload":{"summary":"disk 90%","severity":"critical"}}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	resp := bodyMap(t, w)
	assert.Equal(t, "success", resp["status"])
	assert.Equal(t, "db-90", resp["dedup_key"])
	assert.Equal(t, "pagerduty", rec.last().Source)
}

func TestFeishuText(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"msg_type":"text","content":{"text":"磁盘告警\n使用率 92%"}}`)
	require.Equal(t, http.StatusOK, w.Code, "feishu envelope is HTTP 200")
	resp := bodyMap(t, w)
	assert.EqualValues(t, 0, resp["code"])
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "磁盘告警", ev.Title, "first line becomes the title")
	assert.Equal(t, "mysrc", ev.Source, "token source wins over platform default")
}

func TestFeishuSourceFallback(t *testing.T) {
	reg := webhook.NewRegistry()
	reg.AddFullEntry("nosrc", webhook.Entry{Protocols: protocol.All})
	rec := &recorder{}
	h := New(reg, rec, "n")
	w := hookReq(h, http.MethodPost, "/hook/nosrc", `{"msg_type":"text","content":{"text":"hi"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "feishu-bot", rec.last().Source, "empty token source falls back to the platform default")
}

// The one irreducible ambiguity: {"msgtype":"text","text":{"content":…}}
// is byte-identical for wecom and dingtalk. Enablement decides.
func TestWeComDingTalkAmbiguity(t *testing.T) {
	// both enabled → wecom default, ambiguity tagged
	h, rec := newHook(t)
	payload := `{"msgtype":"text","text":{"content":"deploy done"}}`
	w := hookReq(h, http.MethodPost, "/hook/tok-all", payload)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 0, bodyMap(t, w)["errcode"], "wecom envelope")
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "mysrc", ev.Source)
	assert.Equal(t, "wecom", ev.Tags["compat.ambiguous"], "default resolution is tagged")

	// only dingtalk enabled → the fallback flips the same payload
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-ding", webhook.Entry{Source: "ding", Protocols: []string{protocol.Webhook, protocol.DingTalk}})
	rec2 := &recorder{}
	h2 := New(reg, rec2, "n")
	w = hookReq(h2, http.MethodPost, "/hook/tok-ding", payload)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 0, bodyMap(t, w)["errcode"])
	assert.Equal(t, "ding", rec2.last().Source)
	assert.Equal(t, "dingtalk", rec2.last().Tags["compat.ambiguous"])

	// unique dingtalk features (at object) resolve decisively
	w = hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"msgtype":"text","text":{"content":"hi"},"at":{"isAtAll":true}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, rec.last().Tags, "compat.ambiguous", "at-object pick is decisive")
}

func TestDingTalkUniqueMsgTypes(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"msgtype":"actionCard","actionCard":{"title":"发布","text":"版本 v2 已上线"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "发布", rec.last().Title)
}

func TestWeComUniqueMsgTypes(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"msgtype":"news","news":{"articles":[{"title":"周报","description":"12 条"}]}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, rec.last().Title, "周报")
}

func TestSimpleNtfyGotify(t *testing.T) {
	h, rec := newHook(t)
	// ntfy: topic present
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"topic":"sensors","title":"Garage","message":"38.5C","priority":4}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "sensors", rec.last().SourceRef)
	// gotify: message + numeric priority, no topic
	w = hookReq(h, http.MethodPost, "/hook/tok-all", `{"title":"backup","message":"done","priority":2}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, bellapi.SeverityInfo, rec.last().Severity)
}

func TestNtfyHeaderMode(t *testing.T) {
	h, rec := newHook(t)
	req := httptest.NewRequest(http.MethodPost, "/hook/tok-all", strings.NewReader("job finished"))
	req.Header.Set("X-Title", "cron")
	req.Header.Set("X-Priority", "urgent")
	req.Header.Set("X-Tags", "ci,green")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "cron", ev.Title)
	assert.Equal(t, "job finished", ev.Body)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity, "urgent → critical")
	assert.Contains(t, ev.Tags, "tag_ci")
}

func TestBarkPathForm(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodGet, "/hook/tok-all/客厅有人/前院逗留40秒?level=critical&sound=bell", "")
	require.Equal(t, http.StatusOK, w.Code)
	resp := bodyMap(t, w)
	assert.EqualValues(t, 200, resp["code"], "bark server response shape")
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "客厅有人", ev.Title)
	assert.Equal(t, "前院逗留40秒", ev.Body)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity)
	assert.Equal(t, "tok-all", ev.SourceRef, "key = the ingest token")
}

func TestBarkJSONForm(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"device_key":"tok-all","title":"磁盘将满","body":"/dev/sda1 91%","level":"critical"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "磁盘将满", rec.last().Title)
	assert.Equal(t, bellapi.SeverityCritical, rec.last().Severity)
}

func TestProtocolDisabled(t *testing.T) {
	h, rec := newHook(t)
	// token only speaks webhook: PD payload → Bell 403
	w := hookReq(h, http.MethodPost, "/hook/tok-web",
		`{"routing_key":"rk","event_action":"trigger","payload":{"summary":"x"}}`)
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "protocol_disabled", bodyMap(t, w)["error"].(map[string]any)["code"])
	assert.Nil(t, rec.last())

	// feishu-shaped senders get the platform envelope so their error
	// handling keeps working
	w = hookReq(h, http.MethodPost, "/hook/tok-web", `{"msg_type":"text","content":{"text":"hi"}}`)
	require.Equal(t, http.StatusOK, w.Code, "feishu answers 200 + code")
	assert.EqualValues(t, 900002, bodyMap(t, w)["code"])

	// bark path form on a webhook-only token → 403
	w = hookReq(h, http.MethodGet, "/hook/tok-web/title/body", "")
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestUnknownToken(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/nope", `{"title":"x"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	assert.Nil(t, rec.last())
}

func TestUnrecognizedPayload(t *testing.T) {
	h, _ := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"nothing":"matches"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = hookReq(h, http.MethodPost, "/hook/tok-all", `plain text without headers`)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestMethodGate(t *testing.T) {
	h, _ := newHook(t)
	w := hookReq(h, http.MethodDelete, "/hook/tok-all", "")
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = hookReq(h, http.MethodGet, "/hook", "")
	require.Equal(t, http.StatusNotFound, w.Code, "no token in path")
}

func TestBadEnvelopeStillValidated(t *testing.T) {
	h, _ := newHook(t)
	// detected as Bell envelope (severity key) but severity invalid → 400
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"title":"x","severity":"bogus"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "bad_severity", bodyMap(t, w)["error"].(map[string]any)["code"])
}

func signFeishu(secret, ts, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + nonce + "\n"))
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func signDingTalk(secret, ts string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestFeishuSignVerification(t *testing.T) {
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-feishu", webhook.Entry{
		Source: "fs", Protocols: []string{protocol.Feishu}, BotSecret: "sec-hit",
	})
	rec := &recorder{}
	h := New(reg, rec, "n")

	body := `{"msg_type":"text","content":{"text":"signed"}}`
	seconds := time.Now().Unix() // seconds-era senders (official example style)
	nonce := "abcd"
	sig := signFeishu("sec-hit", itoa(seconds), nonce, []byte(body))

	req := httptest.NewRequest(http.MethodPost, "/hook/tok-feishu", strings.NewReader(body))
	req.Header.Set("X-Lark-Request-Timestamp", itoa(seconds))
	req.Header.Set("X-Lark-Request-Nonce", nonce)
	req.Header.Set("X-Lark-Signature", sig)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 0, bodyMap(t, w)["code"], "valid sign accepted")
	require.NotNil(t, rec.last())

	// invalid sign → platform code 9498
	req = httptest.NewRequest(http.MethodPost, "/hook/tok-feishu", strings.NewReader(body))
	req.Header.Set("X-Lark-Request-Timestamp", itoa(seconds))
	req.Header.Set("X-Lark-Request-Nonce", nonce)
	req.Header.Set("X-Lark-Signature", "bogus")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 9498, bodyMap(t, w)["code"])
	assert.Equal(t, 1, rec.count(), "rejected event must not publish")
}

func TestDingTalkSignVerification(t *testing.T) {
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-ding", webhook.Entry{
		Source: "dg", Protocols: []string{protocol.DingTalk}, BotSecret: "sec-ding",
	})
	rec := &recorder{}
	h := New(reg, rec, "n")

	ts := time.Now().UnixMilli()
	q := url.Values{}
	q.Set("timestamp", itoa(ts))
	q.Set("sign", signDingTalk("sec-ding", itoa(ts)))
	payload := `{"msgtype":"text","text":{"content":"signed"}}`
	w := hookReq(h, http.MethodPost, "/hook/tok-ding?"+q.Encode(), payload)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 0, bodyMap(t, w)["errcode"], "valid sign accepted")

	w = hookReq(h, http.MethodPost, "/hook/tok-ding?timestamp=1&sign=zz", payload)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 310000, bodyMap(t, w)["errcode"], "bad sign → platform code")
	assert.Equal(t, 1, rec.count(), "rejected event must not publish")
}

func itoa(n int64) string {
	return strings.TrimSpace(jsonNumber(n))
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ── coverage complements: rejection envelopes per platform, PUT method,
// bark POST path-form with body, source fallbacks, white-box helpers ──

func TestRejectDisabledWeComAndDingTalkEnvelopes(t *testing.T) {
	h, rec := newHook(t)
	// wecom-shaped payload on a webhook-only token → wecom errcode envelope
	w := hookReq(h, http.MethodPost, "/hook/tok-web", `{"msgtype":"text","text":{"content":"x"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 40008, bodyMap(t, w)["errcode"])
	// dingtalk-shaped (unique link msgtype) → dingtalk errcode envelope
	w = hookReq(h, http.MethodPost, "/hook/tok-web", `{"msgtype":"link","link":{"title":"t","text":"b","messageUrl":"https://x"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 400010, bodyMap(t, w)["errcode"])
	assert.Nil(t, rec.last())
}

func TestWecomEmptyContentRejection(t *testing.T) {
	h, _ := newHook(t)
	// detected as wecom, empty content → platform envelope 40008 via payloadErr
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"msgtype":"text","text":{"content":""}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 40008, bodyMap(t, w)["errcode"])
}

func TestFeishuEmptyContentRejection(t *testing.T) {
	h, _ := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all", `{"msg_type":"text","content":{"text":""}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 900002, bodyMap(t, w)["code"])
}

func TestPutMethodNtfyHeaderMode(t *testing.T) {
	h, rec := newHook(t)
	req := httptest.NewRequest(http.MethodPut, "/hook/tok-all", strings.NewReader("done"))
	req.Header.Set("X-Click", "https://example.com") // any ntfy header switches mode
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "notification", rec.last().Title, "no X-Title → default title")
}

func TestBarkPostPathFormWithJSONBody(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all/客厅有人", `{"body":"前院逗留40秒","level":"timeSensitive"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 200, bodyMap(t, w)["code"])
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "客厅有人", ev.Title, "path segment title")
	assert.Equal(t, "前院逗留40秒", ev.Body, "JSON body fills the body")
	assert.Equal(t, bellapi.SeverityError, ev.Severity)
}

func TestBarkPathFormEmptySegments(t *testing.T) {
	h, rec := newHook(t)
	// double slashes collapse: /hook/{tok}//客厅 → one segment → bark path form
	w := hookReq(h, http.MethodPost, "/hook/tok-all//%E5%AE%A2%E5%8E%85", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 200, bodyMap(t, w)["code"])
	assert.Equal(t, "客厅", rec.last().Title)
}

func TestSourceFallbacksWhiteBox(t *testing.T) {
	h, _ := newHook(t)
	// token source empty → per-protocol defaults for the four non-baked protocols
	assert.Equal(t, "custom", h.sourceFor(webhook.Entry{}, protocol.Webhook))
	assert.Equal(t, "feishu-bot", h.sourceFor(webhook.Entry{}, protocol.Feishu))
	assert.Equal(t, "wecom-bot", h.sourceFor(webhook.Entry{}, protocol.WeCom))
	assert.Equal(t, "dingtalk-bot", h.sourceFor(webhook.Entry{}, protocol.DingTalk))
	// baked-source protocols keep "" here (the decoder sets its own)
	assert.Equal(t, "", h.sourceFor(webhook.Entry{}, protocol.Grafana))
	// token source wins over everything
	assert.Equal(t, "bound", h.sourceFor(webhook.Entry{Source: "bound"}, protocol.Grafana))
}

func TestRobotEventAndPayloadErrWhiteBox(t *testing.T) {
	h, _ := newHook(t)
	ev := h.robotEvent("src", "t", "b", nil, "{}")
	assert.NotNil(t, ev.Tags, "nil tags materialized")

	// a non-PayloadError falls through to the Bell-style 400
	w := httptest.NewRecorder()
	h.payloadErr(w, protocol.Feishu, assertNotPayload{})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

type assertNotPayload struct{}

func (assertNotPayload) Error() string { return "plain error" }

// #113: PagerDuty resolve/acknowledge payloads only carry dedup_key +
// event_action (no routing_key) and must still be detected as PD, subject
// to the token's protocol gate.
func TestPagerDutyResolveWithoutRoutingKey(t *testing.T) {
	h, rec := newHook(t)
	w := hookReq(h, http.MethodPost, "/hook/tok-all",
		`{"dedup_key":"db-90","event_action":"resolve"}`)
	require.Equal(t, http.StatusAccepted, w.Code)
	resp := bodyMap(t, w)
	assert.Equal(t, "success", resp["status"])
	assert.Equal(t, "db-90", resp["dedup_key"])
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "pagerduty", ev.Source)
	assert.True(t, ev.IsResolved())
	assert.Equal(t, "pagerduty/db-90", ev.DedupKey)

	// still gated: a webhook-only token rejects the PD resolve shape
	w = hookReq(h, http.MethodPost, "/hook/tok-web", `{"dedup_key":"db-90","event_action":"resolve"}`)
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "protocol_disabled", bodyMap(t, w)["error"].(map[string]any)["code"])
}

// #113: a token carrying a BotSecret must not let an unsigned ambiguous
// WeCom/DingTalk text payload fall back to WeCom and bypass DingTalk's
// VerifySign. Signed requests still verify and pass.
func TestBotSecretRejectsUnsignedAmbiguousRobotPayload(t *testing.T) {
	reg := webhook.NewRegistry()
	reg.AddFullEntry("tok-bot", webhook.Entry{
		Source: "ops", Protocols: []string{protocol.Webhook, protocol.WeCom, protocol.DingTalk},
		BotSecret: "sec-ding",
	})
	rec := &recorder{}
	h := New(reg, rec, "n")

	payload := `{"msgtype":"text","text":{"content":"hi"}}`
	w := hookReq(h, http.MethodPost, "/hook/tok-bot", payload)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "signature_required", bodyMap(t, w)["error"].(map[string]any)["code"])
	assert.Nil(t, rec.last(), "unsigned ambiguous payload must not publish")

	// signed DingTalk request goes through normal verification
	ts := time.Now().UnixMilli()
	q := url.Values{}
	q.Set("timestamp", itoa(ts))
	q.Set("sign", signDingTalk("sec-ding", itoa(ts)))
	w = hookReq(h, http.MethodPost, "/hook/tok-bot?"+q.Encode(), payload)
	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 0, bodyMap(t, w)["errcode"])
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "ops", ev.Source)
	assert.NotContains(t, ev.Tags, "compat.ambiguous", "decided by signature query params")
}

// #113: ntfy header-mode numeric priority strings ("5") parse correctly and
// X-Tags severity words take the same precedence as the JSON form.
func TestNtfyHeaderPriorityNumericAndTagsSeverity(t *testing.T) {
	h, rec := newHook(t)
	post := func(headers map[string]string) *bellapi.Event {
		req := httptest.NewRequest(http.MethodPost, "/hook/tok-all", strings.NewReader("body"))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		require.Equal(t, http.StatusAccepted, w.Code)
		return rec.last()
	}
	ev := post(map[string]string{"X-Title": "p5", "X-Priority": "5"})
	require.NotNil(t, ev)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity, "ntfy 4/5 numeric string → warning (not degraded to info)")
	ev = post(map[string]string{"X-Title": "p4", "X-Priority": "4"})
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity)

	ev = post(map[string]string{"X-Title": "tagsev", "X-Tags": "warning,fire", "X-Priority": "1"})
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity, "severity word in X-Tags wins over priority")
	assert.Contains(t, ev.Tags, "tag_warning")
	assert.Contains(t, ev.Tags, "tag_fire")
}
