// Package bark parses the Bark-compatible push shape (ADR-006/ADR-016):
// path form /{key}/{title}/{body}, query parameters, and the POST JSON
// body. Existing Bark clients (NAS/Docker scripts) push with a URL swap;
// the push becomes a normal event that rules route onward. Unknown Bark
// parameters are passed through as tags, never rejected. Formerly the
// root-level catch-all endpoint, now a parse library for the universal
// /hook entry (protocol key "bark").
package bark

import (
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps a Bark JSON body.
const MaxBodyBytes = 1 << 20

// Severity maps Bark levels to Bell severities.
func Severity(level string) string {
	switch level {
	case "critical":
		return bellapi.SeverityCritical
	case "timeSensitive":
		return bellapi.SeverityError
	case "active", "passive":
		return bellapi.SeverityInfo
	}
	return bellapi.SeverityInfo
}

type jsonBody struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// Everything below is Bark-specific and only forwarded as tags.
	Level string `json:"level"`
	Sound string `json:"sound"`
	Group string `json:"group"`
	Copy  string `json:"copy"`
	URL   string `json:"url"`
}

// Input carries one Bark-shaped request for Parse (exported for the
// universal /hook entry): the bark key (on /hook this is the ingest
// token), the path segments after it ({title}[/{body}]), the query
// parameters, and the raw POST body (may be empty for the pure path form).
type Input struct {
	Key   string
	Segs  []string
	Query url.Values
	Body  []byte
}

// Parse combines the three Bark transport forms — GET/POST
// /{key}/{title}/{body}, query parameters, and the POST JSON body — into
// one normalized event. The key becomes SourceRef (sender identity); the
// key value itself is deliberately kept out of the tags so the credential
// never leaks into rendered notifications.
func Parse(in Input, node string, now time.Time) (*bellapi.Event, error) {
	title, body := "", ""
	if len(in.Segs) > 0 {
		title = in.Segs[0]
	}
	if len(in.Segs) > 1 {
		body = in.Segs[1]
	}

	q := in.Query
	if v := q.Get("title"); v != "" {
		title = v
	}
	if v := q.Get("body"); v != "" {
		body = v
	}

	tags := map[string]string{}
	for _, p := range []string{"sound", "group", "copy", "url", "isArchive", "autoCopy", "badge"} {
		if v := q.Get(p); v != "" {
			tags["bark."+p] = v
		}
	}
	level := q.Get("level")

	if len(in.Body) > 0 {
		var jb jsonBody
		if err := json.Unmarshal(in.Body, &jb); err == nil {
			if jb.Title != "" {
				title = jb.Title
			}
			if jb.Body != "" {
				body = jb.Body
			}
			if jb.Level != "" {
				level = jb.Level
			}
			for _, p := range []struct{ key, val string }{
				{"bark.sound", jb.Sound}, {"bark.group", jb.Group}, {"bark.copy", jb.Copy}, {"bark.url", jb.URL},
			} {
				if p.val != "" {
					tags[p.key] = p.val
				}
			}
		}
	}

	if title == "" && body == "" {
		return nil, errMissing
	}
	if title == "" {
		title = "bark"
	}

	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "bark",
		SourceRef: in.Key,
		Type:      "bark.push",
		Severity:  Severity(level),
		Title:     title,
		Body:      body,
		Tags:      tags,
		DedupKey:  bellapi.AutoDedupKey("bark", "bark.push", in.Key),
		Node:      node,
		FiredAt:   now,
		CreatedAt: now,
		RawJSON:   string(in.Body),
	}, nil
}

var errMissing = errors.New("title or body required")
