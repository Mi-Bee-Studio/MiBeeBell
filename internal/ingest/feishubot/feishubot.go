// Package feishubot implements the Feishu (飞书) custom-robot compatible
// route (#86): POST /api/ingest/feishu-bot/{token} accepts the payload that
// external systems natively send to a Feishu custom robot webhook
// (open.feishu.cn/open-apis/bot/v2/hook/...). Repointing an existing sender
// at MiBeeBell is a URL swap; the Feishu response envelope ({"code":..,
// "msg":..}) is mirrored so senders' existing error handling keeps working.
//
// Signature security mode: Feishu senders configured with a secret add the
// X-Lark-Request-Timestamp / X-Lark-Request-Nonce headers and
// X-Lark-Signature = base64(HMAC-SHA256(timestamp+"\n"+nonce+"\n"+body,
// secret)). When the entry carries a bot_secret, this route verifies
// exactly that construction (constant-time compare) and answers code 9498
// (the platform's own "sign match fail" code) on mismatch.
package feishubot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
)

// Handler serves the Feishu custom-robot compatible root.
type Handler struct {
	mount botcompat.Mount
}

// New builds the handler.
func New(entries botcompat.EntrySource, bus botcompat.Publisher, node string) *Handler {
	return &Handler{mount: botcompat.Mount{
		Entries: entries, Bus: bus, Node: node, Limit: botcompat.NewLimiter(), Now: time.Now,
	}}
}

// feishu envelope codes mirror the platform API.
const (
	codeOK          = 0
	codeInvalidJSON = 900001 // platform-adjacent: unparseable body (no platform twin)
	codeBadMsgType  = 900002 // platform-adjacent: unsupported msg_type
	codeBadSign     = 9498   // platform: sign match fail
)

type payload struct {
	MsgType string `json:"msg_type"`
	Content struct {
		Text string `json:"text"`
		Post struct {
			ZhCn struct {
				Title   string       `json:"title"`
				Content [][]postNode `json:"content"`
			} `json:"zh_cn"`
			EnUs struct {
				Title   string       `json:"title"`
				Content [][]postNode `json:"content"`
			} `json:"en_us"`
		} `json:"post"`
	} `json:"content"`
	Card struct {
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
		} `json:"header"`
		Elements []struct {
			Tag  string `json:"tag"`
			Text struct {
				Content string `json:"content"`
			} `json:"text"`
			Markdown string `json:"markdown"`
			Fields   []struct {
				IsShort bool `json:"is_short"`
				Text    struct {
					Tag     string `json:"tag"`
					Content string `json:"content"`
				} `json:"text"`
			} `json:"fields"`
		} `json:"elements"`
	} `json:"card"`
}

// postNode is one inline node of a post (rich text) message.
type postNode struct {
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Content  string `json:"content"`
	Href     string `json:"href"`
	UserName string `json:"user_name"`
}

type envelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// WriteEnvelope answers in the Feishu response envelope ({"code","msg"},
// always HTTP 200) — exported for the universal /hook entry so its feishu
// protocol replies exactly like the platform.
func WriteEnvelope(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK) // Feishu answers HTTP 200 with a code
	_ = json.NewEncoder(w).Encode(envelope{Code: code, Msg: msg})
}

// Decode extracts title/body/tags from a Feishu robot payload (exported for
// the universal /hook entry). Payload-level problems return a
// *botcompat.PayloadError carrying the platform envelope code.
func Decode(raw []byte) (string, string, map[string]string, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", nil, &botcompat.PayloadError{Code: codeInvalidJSON, Message: "body must be a Feishu robot JSON object: " + err.Error()}
	}
	var text string
	var title string
	tags := map[string]string{"feishu.msg_type": p.MsgType}
	switch p.MsgType {
	case "text":
		text = p.Content.Text
	case "post":
		// rich text: title + text/at/a nodes joined; zh_cn preferred, en_us fallback
		post := p.Content.Post.ZhCn
		if post.Title == "" && len(post.Content) == 0 {
			post = p.Content.Post.EnUs
		}
		var parts []string
		for _, line := range post.Content {
			for _, node := range line {
				switch node.Tag {
				case "text", "a":
					if node.Text != "" {
						parts = append(parts, node.Text)
					} else if node.Content != "" {
						parts = append(parts, node.Content)
					}
				case "at":
					if node.UserName != "" {
						parts = append(parts, "@"+node.UserName)
					}
				}
			}
		}
		text = strings.TrimSpace(strings.Join(append([]string{post.Title}, parts...), "\n"))
	case "interactive":
		// cards: header title + div texts + markdown + field contents
		var parts []string
		if p.Card.Header.Title.Content != "" {
			parts = append(parts, p.Card.Header.Title.Content)
		}
		for _, el := range p.Card.Elements {
			if el.Text.Content != "" {
				parts = append(parts, el.Text.Content)
			}
			if el.Markdown != "" {
				parts = append(parts, el.Markdown)
			}
			for _, f := range el.Fields {
				if f.Text.Content != "" {
					parts = append(parts, f.Text.Content)
				}
			}
		}
		text = strings.Join(parts, "\n")
	default:
		metrics.IngestRejected.WithLabelValues("feishu_bad_msgtype").Inc()
		return "", "", nil, &botcompat.PayloadError{Code: codeBadMsgType, Message: "unsupported msg_type: " + p.MsgType}
	}
	if strings.TrimSpace(text) == "" {
		metrics.IngestRejected.WithLabelValues("feishu_empty_content").Inc()
		return "", "", nil, &botcompat.PayloadError{Code: codeBadMsgType, Message: "empty content"}
	}
	title, text = botcompat.SplitTitleBody(text)
	return title, text, tags, nil
}

// DecodeJSONErr reports whether err is a decode failure caused by an
// unparseable body (as opposed to a bad msg_type), so callers can pick the
// envelope code without knowing the platform's numbering.
func DecodeJSONErr(err error) bool {
	var pe *botcompat.PayloadError
	return errors.As(err, &pe) && pe.Code == codeInvalidJSON
}

// ServeHTTP answers POST /api/ingest/feishu-bot/{token}.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := h.mount.Gate(w, r, "feishu-bot")
	if !ok {
		return
	}
	_, botSecret, _ := h.mount.Entries.Entry(token)
	raw, err := io.ReadAll(io.LimitReader(r.Body, botcompat.MaxBodyBytes))
	if err != nil {
		WriteEnvelope(w, codeInvalidJSON, "read body: "+err.Error())
		return
	}
	if botSecret != "" && !VerifySignHeaders(botSecret, r, raw, h.mount.Now()) {
		metrics.IngestRejected.WithLabelValues("feishu_bad_sign").Inc()
		WriteEnvelope(w, codeBadSign, "invalid sign")
		return
	}
	title, text, tags, err := Decode(raw)
	if err != nil {
		var pe *botcompat.PayloadError
		if errors.As(err, &pe) {
			WriteEnvelope(w, pe.Code, pe.Message)
			return
		}
		WriteEnvelope(w, codeInvalidJSON, err.Error())
		return
	}
	source := h.sourceFor(token)
	ev := h.mount.NewEvent(source, "compat.message", title, text, tags, string(raw))
	h.mount.Bus.Publish(ev)
	WriteEnvelope(w, codeOK, "success")
}

// VerifySignHeaders verifies the Lark signature trio (X-Lark-Request-
// Timestamp / -Nonce / -Signature = base64(HMAC-SHA256(ts+"\n"+nonce+"\n"+
// body, secret))) against secret; exported for the universal /hook entry.
func VerifySignHeaders(secret string, r *http.Request, body []byte, now time.Time) bool {
	ts := r.Header.Get("X-Lark-Request-Timestamp")
	nonce := r.Header.Get("X-Lark-Request-Nonce")
	sig := r.Header.Get("X-Lark-Signature")
	if ts == "" || nonce == "" || sig == "" {
		return false
	}
	ms, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	// Feishu senders historically send SECONDS in this header (the official
	// example code does time.time()); ms-era senders exist too — accept both.
	stamp := ms
	if ms < 1e12 { // seconds-since-epoch, not milliseconds
		stamp = ms * 1000
	}
	if d := now.Sub(time.UnixMilli(stamp)); d > 300*time.Second || d < -300*time.Second {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + nonce + "\n"))
	mac.Write(body)
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(sig))
}

func (h *Handler) sourceFor(token string) string {
	source, _, known := h.mount.Entries.Entry(token)
	if !known || source == "" {
		return "feishu-bot"
	}
	return source
}
