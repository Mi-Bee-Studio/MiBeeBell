// Package dingtalkbot implements the DingTalk (钉钉) custom-robot compatible
// route (#86): POST /api/ingest/dingtalk-bot/{token} accepts the payload
// that external systems natively send to a DingTalk custom robot webhook
// (oapi.dingtalk.com/robot/send?access_token=...). Repointing an existing
// sender at MiBeeBell is a URL swap; the DingTalk response envelope
// ({"errcode":..,"errmsg":..}) is mirrored so senders' existing error
// handling keeps working.
//
// Sign security mode: DingTalk senders configured with a secret append
// &timestamp=<ms>&sign=<urlencoded base64(HMAC-SHA256("\n"-joined
// timestamp+"\n"+secret))> to the URL. When the entry carries a bot_secret,
// this route verifies exactly that construction (constant-time compare)
// and answers errcode 310000 on mismatch — the platform's own code.
// Keyword mode is sender-side filtering: nothing to verify here; document
// that the route path itself can carry the keyword via the entry name.
package dingtalkbot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
)

// Handler serves the DingTalk custom-robot compatible root.
type Handler struct {
	mount botcompat.Mount
}

// New builds the handler.
func New(entries botcompat.EntrySource, bus botcompat.Publisher, node string) *Handler {
	return &Handler{mount: botcompat.Mount{
		Entries: entries, Bus: bus, Node: node, Limit: botcompat.NewLimiter(), Now: time.Now,
	}}
}

// dingtalk envelope codes mirror the platform API.
const (
	errOK          = 0
	errInvalidJSON = 400004 // platform: invalid JSON
	errBadMsgType  = 400010 // platform: unsupported message type
	errSign        = 310000 // platform: signature check failed
)

type payload struct {
	MsgType string `json:"msgtype"`
	Text    struct {
		Content string `json:"content"`
	} `json:"text"`
	Markdown struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	} `json:"markdown"`
	Link struct {
		Title      string `json:"title"`
		Text       string `json:"text"`
		MessageURL string `json:"messageUrl"`
		PicURL     string `json:"picUrl"`
	} `json:"link"`
	ActionCard struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	} `json:"actionCard"`
	At struct {
		AtMobiles []string `json:"atMobiles"`
		IsAtAll   bool     `json:"isAtAll"`
	} `json:"at"`
}

type envelope struct {
	Errcode int    `json:"errcode"`
	Errmsg  string `json:"errmsg"`
}

// WriteEnvelope answers in the DingTalk response envelope
// ({"errcode","errmsg"}, always HTTP 200) — exported for the universal
// /hook entry so its dingtalk protocol replies exactly like the platform.
func WriteEnvelope(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK) // DingTalk answers HTTP 200 with an errcode
	_ = json.NewEncoder(w).Encode(envelope{Errcode: code, Errmsg: msg})
}

// ErrSign is the platform's "signature check failed" errcode, exported for
// the universal /hook entry's error responses.
const ErrSign = errSign

// VerifySign recomputes DingTalk's sign (HMAC-SHA256 over timestamp+"\n"+
// secret, base64, then URL-escaped by the sender) and compares in constant
// time; exported for the universal /hook entry. Timestamps drift more than
// 60s away are rejected (replay window).
func VerifySign(secret string, q url.Values, now time.Time) bool {
	ts := q.Get("timestamp")
	sig := q.Get("sign")
	if ts == "" || sig == "" {
		return false
	}
	ms, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.UnixMilli(ms)); d > 60*time.Second || d < -60*time.Second {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	// The sender URL-escapes the base64 for transport; net/url has already
	// unescaped q.Get("sign") by the time we see it - compare raw base64.
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(sig))
}

// Decode extracts title/body/tags from a DingTalk custom-robot payload
// (exported for the universal /hook entry). Payload-level problems return a
// *botcompat.PayloadError carrying the platform errcode.
func Decode(raw []byte) (string, string, map[string]string, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", nil, &botcompat.PayloadError{Code: errInvalidJSON, Message: "body must be a DingTalk robot JSON object: " + err.Error()}
	}
	var title, text string
	tags := map[string]string{"dingtalk.msgtype": p.MsgType}
	switch p.MsgType {
	case "text":
		text = p.Text.Content
	case "markdown":
		title, text = p.Markdown.Title, p.Markdown.Text
	case "link":
		title, text = p.Link.Title, p.Link.Text
		if p.Link.MessageURL != "" {
			tags["dingtalk.link_url"] = p.Link.MessageURL
		}
	case "actionCard":
		title, text = p.ActionCard.Title, p.ActionCard.Text
	default:
		metrics.IngestRejected.WithLabelValues("dingtalk_bad_msgtype").Inc()
		return "", "", nil, &botcompat.PayloadError{Code: errBadMsgType, Message: "unsupported msgtype: " + p.MsgType}
	}
	if strings.TrimSpace(text) == "" {
		metrics.IngestRejected.WithLabelValues("dingtalk_empty_content").Inc()
		return "", "", nil, &botcompat.PayloadError{Code: errBadMsgType, Message: "empty content"}
	}
	if len(p.At.AtMobiles) > 0 {
		tags["dingtalk.at"] = strings.Join(p.At.AtMobiles, "|")
	}
	if p.At.IsAtAll {
		tags["dingtalk.at_all"] = "true"
	}
	if title == "" || title == text {
		title, text = botcompat.SplitTitleBody(text)
	} else {
		text = strings.TrimSpace(text)
	}
	return title, text, tags, nil
}

// ServeHTTP answers POST /api/ingest/dingtalk-bot/{token}.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := h.mount.Gate(w, r, "dingtalk-bot")
	if !ok {
		return
	}
	_, botSecret, _ := h.mount.Entries.Entry(token)
	if botSecret != "" && !VerifySign(botSecret, r.URL.Query(), h.mount.Now()) {
		metrics.IngestRejected.WithLabelValues("dingtalk_bad_sign").Inc()
		WriteEnvelope(w, errSign, "sign does not match")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, botcompat.MaxBodyBytes))
	if err != nil {
		WriteEnvelope(w, errInvalidJSON, "read body: "+err.Error())
		return
	}
	title, text, tags, err := Decode(raw)
	if err != nil {
		var pe *botcompat.PayloadError
		if errors.As(err, &pe) {
			WriteEnvelope(w, pe.Code, pe.Message)
			return
		}
		WriteEnvelope(w, errInvalidJSON, err.Error())
		return
	}
	source := h.sourceFor(token)
	ev := h.mount.NewEvent(source, "compat.message", title, text, tags, string(raw))
	h.mount.Bus.Publish(ev)
	WriteEnvelope(w, errOK, "ok")
}

func (h *Handler) sourceFor(token string) string {
	source, _, known := h.mount.Entries.Entry(token)
	if !known || source == "" {
		return "dingtalk-bot"
	}
	return source
}
