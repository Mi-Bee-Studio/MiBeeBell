// Package hook serves the universal ingest entry /hook/{token}: one
// token-authed URL that feature-detects the incoming payload shape and
// routes it to the matching protocol decoder. Which protocols a token
// accepts is a per-credential property (the registry entry's protocol set,
// migration 014), so the same URL serves Grafana, a DingTalk robot takeover
// and the MiBee internal envelope at once — each token hands out exactly
// the protocols it was created for.
//
// Detection cascade (verdict.proto, with verdict.fallback for the one
// irreducible ambiguity — WeCom vs DingTalk minimal text/markdown, whose
// payloads are byte-identical):
//
//	routing_key+event_action → pagerduty      (100%)
//	msg_type                 → feishu         (100%)
//	msgtype                  → wecom/dingtalk (at/link/actionCard/feedCard =
//	                                           dingtalk; news/template_card/… =
//	                                           wecom; plain text/markdown =
//	                                           per-token enablement, else wecom)
//	alerts[] + grafana-unique fields → grafana, else alertmanager
//	device_key / path form   → bark
//	Bell envelope keys       → webhook (MiBee internal protocol wins ties)
//	topic / message          → simple (ntfy / Gotify)
//	plain body + X-* headers → simple (ntfy header mode)
//
// Every response is written in the detected protocol's own envelope (feishu
// {code,msg}, wecom/dingtalk {errcode,errmsg}, PD {"status":...}, Bark
// {code,message,timestamp}, everything else Bell 202 {event_id}), so
// repointed senders' existing error handling keeps working.
package hook

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/alertmanager"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/bark"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/dingtalkbot"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/feishubot"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/grafana"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/httpx"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/pagerduty"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/protocol"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/simple"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/wecombot"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps hook payloads (Alertmanager groups can be large; every
// other protocol stays far below this).
const MaxBodyBytes = 4 << 20

// EntrySource resolves an ingest token to its full entry (source, bot
// secret, protocol set); satisfied by *webhook.Registry.
type EntrySource interface {
	FullEntry(token string) (webhook.Entry, bool)
}

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

// Handler serves /hook/{token}[/...].
type Handler struct {
	entries EntrySource
	bus     Publisher
	node    string
	now     func() time.Time
	lim     botcompat.Limiter
}

// New builds the handler.
func New(entries EntrySource, bus Publisher, node string) *Handler {
	return &Handler{entries: entries, bus: bus, node: node, now: time.Now, lim: botcompat.NewLimiter()}
}

// verdict is the detection outcome: proto is the primary classification,
// fallback the sibling protocol for the wecom/dingtalk ambiguity.
type verdict struct {
	proto    string
	fallback string
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/hook/")
	token, extra, _ := strings.Cut(rest, "/")
	if token == "" {
		httpx.Error(w, http.StatusNotFound, "not_found", "expected /hook/{token}")
		return
	}
	entry, ok := h.entries.FullEntry(token)
	if !ok {
		metrics.IngestRejected.WithLabelValues("unknown_token").Inc()
		httpx.Error(w, http.StatusNotFound, "unknown_token", "ingest token not found")
		return
	}
	if !h.lim.Allow(token, h.now()) {
		metrics.IngestRejected.WithLabelValues("rate_limited").Inc()
		w.Header().Set("Retry-After", "1")
		httpx.Error(w, http.StatusTooManyRequests, "rate_limited",
			"ingest rate limit exceeded (burst 120, sustained 5/s per token)")
		return
	}

	switch r.Method {
	case http.MethodGet:
		// GET has no body: only the Bark path form makes sense here.
		h.barkPath(w, r, token, entry, splitSegs(extra), nil)
	case http.MethodPost, http.MethodPut:
		var segs []string
		if extra != "" {
			// Path segments after the token: Bark path form, whatever the
			// body carries alongside.
			segs = splitSegs(extra)
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes))
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "read_body", err.Error())
			return
		}
		if segs != nil {
			h.barkPath(w, r, token, entry, segs, raw)
			return
		}
		h.post(w, r, token, entry, raw)
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET/POST/PUT only")
	}
}

// splitSegs splits the Bark path form's remainder into non-empty segments.
func splitSegs(extra string) []string {
	parts := strings.Split(extra, "/")
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// barkPath delivers the Bark path form (protocol gate + parse + publish +
// Bark server response shape).
func (h *Handler) barkPath(w http.ResponseWriter, r *http.Request, token string, entry webhook.Entry, segs []string, body []byte) {
	if !entry.Accepts(protocol.Bark) {
		metrics.IngestRejected.WithLabelValues("protocol_disabled").Inc()
		httpx.Error(w, http.StatusForbidden, "protocol_disabled", "bark protocol not enabled for this token")
		return
	}
	metrics.IngestProtocols.WithLabelValues(protocol.Bark).Inc()
	ev, err := bark.Parse(bark.Input{Key: token, Segs: segs, Query: r.URL.Query(), Body: body}, h.node, h.now())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "missing_fields", err.Error())
		return
	}
	h.bus.Publish(ev)
	// Bark server response shape so existing clients treat it as success.
	httpx.JSON(w, http.StatusOK, map[string]any{"code": 200, "message": "success", "timestamp": h.now().UnixMilli()})
}

// post classifies and decodes a body-carrying request.
func (h *Handler) post(w http.ResponseWriter, r *http.Request, token string, entry webhook.Entry, raw []byte) {
	// Non-JSON bodies with ntfy X-* headers: the ntfy header-mode publish.
	if !isJSONObject(raw) && ntfyHeaders(r) {
		if !entry.Accepts(protocol.Simple) {
			metrics.IngestRejected.WithLabelValues("protocol_disabled").Inc()
			httpx.Error(w, http.StatusForbidden, "protocol_disabled", "simple protocol not enabled for this token")
			return
		}
		q := r.URL.Query()
		ev, err := simple.ParseHeaderMode(
			r.Header.Get("X-Title"), string(raw), r.Header.Get("X-Priority"),
			r.Header.Get("X-Tags"), firstNonEmpty(r.Header.Get("X-Topic"), q.Get("topic")),
			h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "missing_fields", err.Error())
			return
		}
		h.bus.Publish(ev)
		httpx.JSON(w, http.StatusAccepted, map[string]string{"event_id": ev.ID})
		return
	}

	keys := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &keys); err != nil {
			keys = nil
		}
	}
	v := detect(keys, r)
	if v.proto == "" {
		metrics.IngestRejected.WithLabelValues("unrecognized").Inc()
		httpx.Error(w, http.StatusBadRequest, "unrecognized",
			"payload matches no known protocol shape (alertmanager, pagerduty, grafana, simple, bark, feishu, wecom, dingtalk, bell envelope)")
		return
	}
	// Resolve the wecom/dingtalk ambiguity against the token's protocol set:
	// the primary wins unless only the sibling is enabled.
	proto := v.proto
	if !entry.Accepts(proto) && v.fallback != "" && entry.Accepts(v.fallback) {
		proto = v.fallback
	}
	if !entry.Accepts(proto) {
		metrics.IngestRejected.WithLabelValues("protocol_disabled").Inc()
		h.rejectDisabled(w, proto)
		return
	}
	// Signature-mode guard for the one shared WeCom/DingTalk text shape:
	// when the token carries a BotSecret AND accepts DingTalk, an unsigned
	// ambiguous payload must not fall back to WeCom (which has no signature
	// mechanism) and bypass DingTalk's VerifySign. Signed requests are
	// already detected as DingTalk decisively (timestamp+sign query) and go
	// through normal verification below.
	if entry.BotSecret != "" && v.fallback != "" && entry.Accepts(protocol.DingTalk) {
		metrics.IngestRejected.WithLabelValues("signature_required").Inc()
		httpx.Error(w, http.StatusBadRequest, "signature_required",
			"this token has a bot_secret: signed requests are required for the shared msgtype text/markdown payload")
		return
	}

	metrics.IngestProtocols.WithLabelValues(proto).Inc()
	source := h.sourceFor(entry, proto)
	switch proto {
	case protocol.Webhook:
		ev, err := webhook.DecodeEnvelope(raw, source, h.node, h.now())
		if err != nil {
			var se *webhook.StatusError
			if errors.As(err, &se) {
				httpx.Error(w, se.Status, se.Code, se.Message)
				return
			}
			httpx.Error(w, http.StatusBadRequest, "bad_json", err.Error())
			return
		}
		h.bus.Publish(ev)
		httpx.JSON(w, http.StatusAccepted, map[string]string{"event_id": ev.ID})

	case protocol.PagerDuty:
		ev, dedupKey, err := pagerduty.Parse(raw, h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "bad_payload", err.Error())
			return
		}
		h.bus.Publish(ev)
		// PD-compatible ack: 202 + status/dedup_key so PD SDKs and tools
		// that check the body also accept the response.
		httpx.JSON(w, http.StatusAccepted, map[string]any{
			"status": "success", "dedup_key": dedupKey, "event_id": ev.ID,
			"message": "event accepted", "errors": []string{},
		})

	case protocol.Alertmanager:
		evs, err := alertmanager.Parse(raw, h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "bad_json", "not an Alertmanager webhook payload: "+err.Error())
			return
		}
		ids := make([]string, 0, len(evs))
		for _, ev := range evs {
			h.bus.Publish(ev)
			ids = append(ids, ev.ID)
		}
		httpx.JSON(w, http.StatusAccepted, map[string]any{"event_ids": ids})

	case protocol.Grafana:
		ev, err := grafana.Parse(raw, h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "bad_json", "not a Grafana webhook payload: "+err.Error())
			return
		}
		h.bus.Publish(ev)
		httpx.JSON(w, http.StatusAccepted, map[string]string{"event_id": ev.ID})

	case protocol.Simple:
		ev, err := simple.Parse(raw, h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "bad_json", "not a simple-JSON payload: "+err.Error())
			return
		}
		h.bus.Publish(ev)
		httpx.JSON(w, http.StatusAccepted, map[string]string{"event_id": ev.ID})

	case protocol.Bark:
		ev, err := bark.Parse(bark.Input{Key: token, Query: r.URL.Query(), Body: raw}, h.node, h.now())
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "missing_fields", err.Error())
			return
		}
		h.bus.Publish(ev)
		httpx.JSON(w, http.StatusOK, map[string]any{"code": 200, "message": "success", "timestamp": h.now().UnixMilli()})

	case protocol.Feishu:
		if entry.BotSecret != "" && !feishubot.VerifySignHeaders(entry.BotSecret, r, raw, h.now()) {
			metrics.IngestRejected.WithLabelValues("feishu_bad_sign").Inc()
			feishubot.WriteEnvelope(w, feishubot.CodeBadSign, "invalid sign")
			return
		}
		title, text, tags, err := feishubot.Decode(raw)
		if err != nil {
			h.payloadErr(w, protocol.Feishu, err)
			return
		}
		h.bus.Publish(h.robotEvent(source, title, text, tags, string(raw)))
		feishubot.WriteEnvelope(w, 0, "success")

	case protocol.WeCom:
		title, text, tags, err := wecombot.Decode(raw)
		if err != nil {
			h.payloadErr(w, protocol.WeCom, err)
			return
		}
		if v.fallback != "" { // shared text/markdown shape: resolution was a default
			tags["compat.ambiguous"] = proto
		}
		h.bus.Publish(h.robotEvent(source, title, text, tags, string(raw)))
		wecombot.WriteEnvelope(w, 0, "ok")

	case protocol.DingTalk:
		if entry.BotSecret != "" && !dingtalkbot.VerifySign(entry.BotSecret, r.URL.Query(), h.now()) {
			metrics.IngestRejected.WithLabelValues("dingtalk_bad_sign").Inc()
			dingtalkbot.WriteEnvelope(w, dingtalkbot.ErrSign, "sign does not match")
			return
		}
		title, text, tags, err := dingtalkbot.Decode(raw)
		if err != nil {
			h.payloadErr(w, protocol.DingTalk, err)
			return
		}
		if v.fallback != "" { // shared text/markdown shape: resolution was a default
			tags["compat.ambiguous"] = proto
		}
		h.bus.Publish(h.robotEvent(source, title, text, tags, string(raw)))
		dingtalkbot.WriteEnvelope(w, 0, "ok")
	}
}

// detect classifies a JSON body by its top-level feature keys. r supplies
// transport-level hints (DingTalk sign-mode query params, Lark signature
// headers). An empty verdict means "no known shape".
func detect(keys map[string]json.RawMessage, r *http.Request) verdict {
	if len(keys) == 0 {
		return verdict{}
	}
	// PagerDuty Events v2: triggers carry routing_key, while resolve /
	// acknowledge payloads carry only dedup_key + event_action (#113).
	if _, ok := keys["routing_key"]; ok {
		return verdict{proto: protocol.PagerDuty}
	}
	if _, ok := keys["event_action"]; ok {
		return verdict{proto: protocol.PagerDuty}
	}
	if _, ok := keys["msg_type"]; ok {
		return verdict{proto: protocol.Feishu}
	}
	if mt, ok := keys["msgtype"]; ok {
		return pickRobot(mt, keys, r)
	}
	if _, ok := keys["alerts"]; ok {
		for _, g := range []string{"ruleId", "alertUid", "ruleTitle", "ruleUrl",
			"evalMatches", "state", "valueString", "orgName", "ruleTags", "imageUrl"} {
			if _, ok := keys[g]; ok {
				return verdict{proto: protocol.Grafana}
			}
		}
		return verdict{proto: protocol.Alertmanager}
	}
	if _, ok := keys["device_key"]; ok {
		return verdict{proto: protocol.Bark}
	}
	// The MiBee internal envelope wins ties with the simple family: its
	// distinctive keys are checked before ntfy/Gotify's.
	for _, k := range []string{"type", "severity", "source_ref", "dedup_key", "resolved", "body", "lang", "snapshot_url"} {
		if _, ok := keys[k]; ok {
			return verdict{proto: protocol.Webhook}
		}
	}
	if _, ok := keys["topic"]; ok {
		return verdict{proto: protocol.Simple} // ntfy JSON publish
	}
	if _, ok := keys["message"]; ok {
		return verdict{proto: protocol.Simple} // Gotify / ntfy
	}
	if _, ok := keys["title"]; ok {
		return verdict{proto: protocol.Webhook} // bare title is a valid Bell envelope
	}
	return verdict{}
}

// pickRobot resolves msgtype payloads. link/actionCard/feedCard exist only
// on DingTalk; news/template_card/image/file/voice only on WeCom. The
// shared text/markdown shapes are the one irreducible ambiguity: `at` marks
// DingTalk (its top-level at-object), sign-mode query params hint DingTalk,
// and bare text/markdown defaults to WeCom with DingTalk as the fallback
// the token's protocol set can flip to.
func pickRobot(mtRaw json.RawMessage, keys map[string]json.RawMessage, r *http.Request) verdict {
	var mt string
	_ = json.Unmarshal(mtRaw, &mt)
	switch mt {
	case "link", "actionCard", "feedCard":
		return verdict{proto: protocol.DingTalk}
	case "news", "template_card", "image", "file", "voice":
		return verdict{proto: protocol.WeCom}
	}
	if _, ok := keys["at"]; ok {
		return verdict{proto: protocol.DingTalk}
	}
	if q := r.URL.Query(); q.Get("timestamp") != "" && q.Get("sign") != "" {
		return verdict{proto: protocol.DingTalk}
	}
	return verdict{proto: protocol.WeCom, fallback: protocol.DingTalk}
}

// sourceFor resolves the event source: the token's bound default source
// wins; otherwise the protocol keeps its historical per-route default
// (robot routes) or its baked-in source (AM "prometheus", grafana, PD,
// simple, bark).
func (h *Handler) sourceFor(entry webhook.Entry, proto string) string {
	if entry.Source != "" {
		return entry.Source
	}
	switch proto {
	case protocol.Webhook:
		return "custom"
	case protocol.Feishu:
		return "feishu-bot"
	case protocol.WeCom:
		return "wecom-bot"
	case protocol.DingTalk:
		return "dingtalk-bot"
	}
	return ""
}

// robotEvent assembles the shared compat-robot event shape (severity
// warning — robot payloads carry no severity signal; rules classify).
func (h *Handler) robotEvent(source, title, body string, tags map[string]string, raw string) *bellapi.Event {
	now := h.now()
	if tags == nil {
		tags = map[string]string{}
	}
	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    source,
		Type:      "compat.message",
		Severity:  bellapi.SeverityWarning,
		Title:     title,
		Body:      body,
		Tags:      tags,
		Node:      h.node,
		FiredAt:   now,
		CreatedAt: now,
		RawJSON:   raw,
	}
}

// rejectDisabled answers a protocol-disabled rejection in that protocol's
// own envelope, so repointed senders surface the failure the same way they
// would against the platform.
func (h *Handler) rejectDisabled(w http.ResponseWriter, proto string) {
	switch proto {
	case protocol.Feishu:
		feishubot.WriteEnvelope(w, 900002, "feishu protocol not enabled for this token")
	case protocol.WeCom:
		wecombot.WriteEnvelope(w, wecombot.CodeBadMsgType, "wecom protocol not enabled for this token")
	case protocol.DingTalk:
		dingtalkbot.WriteEnvelope(w, dingtalkbot.CodeBadMsgType, "dingtalk protocol not enabled for this token")
	default:
		httpx.Error(w, http.StatusForbidden, "protocol_disabled",
			proto+" protocol not enabled for this token")
	}
}

// payloadErr writes a botcompat.PayloadError in the detected protocol's own
// envelope so repointed senders' error handling keeps working.
func (h *Handler) payloadErr(w http.ResponseWriter, proto string, err error) {
	var pe *botcompat.PayloadError
	if !errors.As(err, &pe) {
		httpx.Error(w, http.StatusBadRequest, "bad_payload", err.Error())
		return
	}
	switch proto {
	case protocol.Feishu:
		feishubot.WriteEnvelope(w, pe.Code, pe.Message)
	case protocol.DingTalk:
		dingtalkbot.WriteEnvelope(w, pe.Code, pe.Message)
	default:
		wecombot.WriteEnvelope(w, pe.Code, pe.Message)
	}
}

// isJSONObject reports whether raw parses as a JSON object (cheap key-level
// pre-check before the real decode; a body may be empty for pure-transport
// forms).
func isJSONObject(raw []byte) bool {
	m := map[string]json.RawMessage{}
	return len(raw) > 0 && json.Unmarshal(raw, &m) == nil
}

// ntfyHeaders reports whether the request carries any of ntfy's
// header-mode publish headers.
func ntfyHeaders(r *http.Request) bool {
	for _, hname := range []string{"X-Title", "X-Message", "X-Priority", "X-Tags", "X-Topic", "X-Click"} {
		if r.Header.Get(hname) != "" {
			return true
		}
	}
	return false
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
