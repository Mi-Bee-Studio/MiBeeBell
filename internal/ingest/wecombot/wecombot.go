// Package wecombot implements the WeCom (企业微信) group-robot compatible
// route (#86): POST /api/ingest/wecom-bot/{token} accepts the payload that
// external systems natively send to a WeCom group robot webhook
// (qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...). Repointing an existing
// sender at MiBeeBell is a URL swap; the WeCom response envelope
// ({"errcode":..,"errmsg":..}) is mirrored so senders' existing error
// handling keeps working. WeCom robots carry no signature mechanism — the
// token IS the credential (same trust as the platform's own ?key= URLs).
package wecombot

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
)

// Handler serves the WeCom group-robot compatible root.
type Handler struct {
	mount botcompat.Mount
}

// New builds the handler; entries resolves tokens (their optional bot
// secret is accepted but unused — WeCom has no signature mechanism).
func New(entries botcompat.EntrySource, bus botcompat.Publisher, node string) *Handler {
	return &Handler{mount: botcompat.Mount{
		Entries: entries, Bus: bus, Node: node, Limit: botcompat.NewLimiter(), Now: time.Now,
	}}
}

// wecom envelope codes mirror the platform API so existing senders branch
// the same way they would against qyapi.weixin.qq.com.
const (
	errOK          = 0
	errInvalidJSON = 40001 // platform uses it for "invalid credential"; here: unparseable body
	errBadMsgType  = 40008 // platform uses it for "invalid message type"
)

type payload struct {
	MsgType string `json:"msgtype"`
	Text    struct {
		Content       string   `json:"content"`
		MentionedList []string `json:"mentioned_list"`
	} `json:"text"`
	Markdown struct {
		Content string `json:"content"`
	} `json:"markdown"`
	News struct {
		Articles []struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			URL         string `json:"url"`
		} `json:"articles"`
	} `json:"news"`
	TemplateCard struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	} `json:"template_card"`
}

type envelope struct {
	Errcode int    `json:"errcode"`
	Errmsg  string `json:"errmsg"`
}

func writeEnvelope(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK) // WeCom always answers HTTP 200 with an errcode
	_ = json.NewEncoder(w).Encode(envelope{Errcode: code, Errmsg: msg})
}

// ServeHTTP answers POST /api/ingest/wecom-bot/{token}.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := h.mount.Gate(w, r, "wecom-bot")
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, botcompat.MaxBodyBytes))
	if err != nil {
		writeEnvelope(w, errInvalidJSON, "read body: "+err.Error())
		return
	}
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		writeEnvelope(w, errInvalidJSON, "body must be a WeCom robot JSON object: "+err.Error())
		return
	}

	var text string
	tags := map[string]string{"wecom.msgtype": p.MsgType}
	switch p.MsgType {
	case "text":
		text = p.Text.Content
		if len(p.Text.MentionedList) > 0 {
			tags["wecom.mentioned"] = strings.Join(p.Text.MentionedList, "|")
		}
	case "markdown":
		text = p.Markdown.Content
	case "news":
		// news cards carry the digest in article titles/descriptions
		var parts []string
		for _, a := range p.News.Articles {
			part := a.Title
			if a.Description != "" {
				part += " — " + a.Description
			}
			parts = append(parts, part)
			if a.URL != "" {
				tags["wecom.news_url"] = a.URL
			}
		}
		text = strings.Join(parts, "\n")
	case "template_card":
		text = p.TemplateCard.Title
		if p.TemplateCard.Description != "" {
			text += "\n" + p.TemplateCard.Description
		}
	default:
		metrics.IngestRejected.WithLabelValues("wecom_bad_msgtype").Inc()
		writeEnvelope(w, errBadMsgType, "unsupported msgtype: "+p.MsgType)
		return
	}
	if text == "" {
		metrics.IngestRejected.WithLabelValues("wecom_empty_content").Inc()
		writeEnvelope(w, errBadMsgType, "empty content")
		return
	}

	title, body := botcompat.SplitTitleBody(text)
	source := h.sourceFor(token)
	ev := h.mount.NewEvent(source, "compat.message", title, body, tags, string(raw))
	h.mount.Bus.Publish(ev)
	writeEnvelope(w, errOK, "ok")
}

func (h *Handler) sourceFor(token string) string {
	source, _, known := h.mount.Entries.Entry(token)
	if !known || source == "" {
		// platform name beats "custom": rules can match it, tags carry the rest
		return "wecom-bot"
	}
	return source
}
