// Package simple parses the ntfy/Gotify-shaped "simple JSON" family:
// {title, message, priority, tags} with tolerant aliases (body/text,
// severity, source_ref). Homelab bridges that cannot customize payloads
// attach without an adapter (issue #5). Formerly the standalone
// /api/ingest/simple endpoint, now a parse library for the universal /hook
// entry (protocol key "simple").
package simple

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps a simple-family payload.
const MaxBodyBytes = 1 << 20

type payload struct {
	Title     string          `json:"title"`
	Message   string          `json:"message"`
	Body      string          `json:"body"`
	Text      string          `json:"text"`
	Severity  string          `json:"severity"`
	Priority  json.RawMessage `json:"priority"` // ntfy 1..5, gotify 0..10, or a word
	Tags      json.RawMessage `json:"tags"`     // ntfy: array; gotify extras: object
	SourceRef string          `json:"source_ref"`
	Topic     string          `json:"topic"` // ntfy convention, used as source_ref fallback
}

// SeverityFromPriority maps the numeric/string priority soup of the simple
// family onto Bell severities. Numbers: ntfy 1-5 and gotify 0-10 share the
// reading "bigger = worse" — 0-3 info, 4-6 warning, 7-10 critical. Strings
// match Bell vocab first, then common synonyms.
func SeverityFromPriority(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return severityFromNumber(n)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.ToLower(strings.TrimSpace(s))
		// Header-mode priorities arrive as strings ("4", "5", "urgent"):
		// parse numeric strings directly instead of degrading to info.
		if n, err := strconv.Atoi(s); err == nil {
			return severityFromNumber(n)
		}
		switch s {
		case "min", "low", "default", "info":
			return bellapi.SeverityInfo
		case "high":
			return bellapi.SeverityWarning
		case "urgent", "max", "critical", "error":
			return bellapi.SeverityCritical
		}
	}
	return ""
}

func severityFromNumber(n int) string {
	switch {
	case n >= 7:
		return bellapi.SeverityCritical
	case n >= 4:
		return bellapi.SeverityWarning
	default:
		return bellapi.SeverityInfo
	}
}

// severityFromTags infers severity from ntfy-style tag words
// (tags: ["warning","fire"] → tag_warning): the first severity word among
// critical/error/warning/info wins (highest first, deterministic).
func severityFromTags(tags map[string]string) string {
	for _, sev := range []string{
		bellapi.SeverityCritical, bellapi.SeverityError,
		bellapi.SeverityWarning, bellapi.SeverityInfo,
	} {
		if _, ok := tags["tag_"+sev]; ok {
			return sev
		}
	}
	return ""
}

// TagsFromRaw flattens both shapes into k/v tags: ntfy ["warning","fire"] →
// {fire:""} style (tag names kept under simple_tag_<n> plus severity word
// consumed separately), gotify {"client::display": {...}} object → stringified
// shallow entries.
func TagsFromRaw(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		for i, t := range arr {
			out["tag_"+t] = ""
			_ = i
		}
		return out
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		for k, v := range obj {
			if s, ok := v.(string); ok {
				out[k] = s
			} else if v != nil {
				out[k] = jsonNumberToString(v)
			}
		}
	}
	return out
}

func jsonNumberToString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// BuildEvent converts a simple payload to a normalized Bell event (exported
// for tests). Severity precedence: explicit severity field > severity-word
// inside tags (ntfy convention: tags:["warning"]) > priority > info.
func BuildEvent(now time.Time, p payload) *bellapi.Event {
	title := p.Title
	if title == "" {
		title = "notification"
	}
	body := p.Message
	if body == "" {
		body = p.Body
	}
	if body == "" {
		body = p.Text
	}

	sev := p.Severity
	switch sev {
	case bellapi.SeverityCritical, bellapi.SeverityError,
		bellapi.SeverityWarning, bellapi.SeverityInfo:
	default:
		sev = ""
	}
	tags := TagsFromRaw(p.Tags)
	if sev == "" {
		sev = severityFromTags(tags)
	}
	if sev == "" {
		sev = SeverityFromPriority(p.Priority)
	}
	if sev == "" {
		sev = bellapi.SeverityInfo
	}

	sourceRef := p.SourceRef
	if sourceRef == "" {
		sourceRef = p.Topic
	}

	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "simple",
		SourceRef: sourceRef,
		Type:      "simple",
		Severity:  sev,
		Title:     title,
		Body:      body,
		Tags:      tags,
		DedupKey:  "simple/" + title + "/" + sourceRef,
		Node:      "",
		FiredAt:   now,
		CreatedAt: now,
	}
}

// Parse decodes a simple-family JSON body into a normalized event
// (exported for the universal /hook entry).
func Parse(raw []byte, node string, now time.Time) (*bellapi.Event, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Title == "" && p.Message == "" && p.Body == "" && p.Text == "" {
		return nil, errEmpty
	}
	ev := BuildEvent(now, p)
	ev.Node = node
	ev.RawJSON = string(raw)
	return ev, nil
}

var errEmpty = errSimple{"at least one of title/message/body/text is required"}

type errSimple struct{ msg string }

func (e errSimple) Error() string { return e.msg }

// ParseHeaderMode decodes an ntfy header-mode publish — plain-text body
// with X-Title / X-Priority / X-Tags (comma separated) / X-Topic headers —
// for the universal /hook entry (exported). Severity follows the same
// precedence as the JSON form: priority word or number, else info.
func ParseHeaderMode(title, message, priority, tagsCSV, topic, node string, now time.Time) (*bellapi.Event, error) {
	if strings.TrimSpace(message) == "" && strings.TrimSpace(title) == "" {
		return nil, errEmpty
	}
	tags := map[string]string{}
	for _, t := range strings.Split(tagsCSV, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags["tag_"+strings.ToLower(t)] = ""
		}
	}
	// Same precedence as the JSON form: a severity word in X-Tags wins over
	// the numeric/word priority header.
	sev := severityFromTags(tags)
	if sev == "" {
		sev = SeverityFromPriority(jsonOrWord(priority))
	}
	if sev == "" {
		sev = bellapi.SeverityInfo
	}
	if title == "" {
		title = "notification"
	}
	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "simple",
		SourceRef: topic,
		Type:      "simple",
		Severity:  sev,
		Title:     title,
		Body:      message,
		Tags:      tags,
		DedupKey:  "simple/" + title + "/" + topic,
		Node:      node,
		FiredAt:   now,
		CreatedAt: now,
	}, nil
}

// jsonOrWord wraps a header-supplied priority ("3", "urgent", "high"…) in a
// JSON string so SeverityFromPriority can parse both shapes uniformly.
func jsonOrWord(priority string) json.RawMessage {
	if priority == "" {
		return nil
	}
	b, _ := json.Marshal(priority)
	return b
}
