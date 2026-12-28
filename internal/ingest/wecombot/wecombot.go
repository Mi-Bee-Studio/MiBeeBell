// Package wecombot decodes the WeCom (企业微信) group-robot payload format —
// what external systems natively send to a WeCom group robot webhook
// (qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...): msgtype text /
// markdown / news / template_card. The universal /hook entry routes
// wecom-shaped payloads here and mirrors the WeCom response envelope
// ({"errcode":..,"errmsg":..}) so repointed senders' existing error
// handling keeps working. WeCom robots carry no signature mechanism — the
// token IS the credential (same trust as the platform's own ?key= URLs).
package wecombot

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
)

// wecom envelope codes mirror the platform API so existing senders branch
// the same way they would against qyapi.weixin.qq.com.
const (
	errOK          = 0
	errInvalidJSON = 40001 // platform uses it for "invalid credential"; here: unparseable body
	errBadMsgType  = 40008 // platform uses it for "invalid message type"
)

// CodeBadMsgType exposes the platform's unsupported-msgtype code for
// callers that reject payloads in the wecom envelope.
const CodeBadMsgType = errBadMsgType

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

// WriteEnvelope answers in the WeCom response envelope ({"errcode","errmsg"},
// always HTTP 200) — exported for the universal /hook entry so its wecom
// protocol replies exactly like the platform.
func WriteEnvelope(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK) // WeCom always answers HTTP 200 with an errcode
	_ = json.NewEncoder(w).Encode(envelope{Errcode: code, Errmsg: msg})
}

// Decode extracts title/body/tags from a WeCom group-robot payload (used by
// the universal /hook entry). Payload-level problems return a
// *botcompat.PayloadError carrying the platform errcode.
func Decode(raw []byte) (string, string, map[string]string, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", nil, &botcompat.PayloadError{Code: errInvalidJSON, Message: "body must be a WeCom robot JSON object: " + err.Error()}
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
		return "", "", nil, &botcompat.PayloadError{Code: errBadMsgType, Message: "unsupported msgtype: " + p.MsgType}
	}
	if text == "" {
		metrics.IngestRejected.WithLabelValues("wecom_empty_content").Inc()
		return "", "", nil, &botcompat.PayloadError{Code: errBadMsgType, Message: "empty content"}
	}
	title, body := botcompat.SplitTitleBody(text)
	return title, body, tags, nil
}
