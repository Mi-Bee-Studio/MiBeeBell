// Package bark implements the Bark-compatible route (ADR-006/ADR-016):
// POST|GET /{key}/{title}/{body} and POST /{key} with a JSON body. Existing
// Bark clients (NAS/Docker scripts) push to MiBeeBell unmodified; the push
// becomes a normal event (source "bark") that rules route to a bark-type
// channel or anywhere else. Unknown Bark parameters are passed through as
// tags, never rejected.
package bark

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/httpx"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

// Handler serves the Bark-compat root.
type Handler struct {
	bus  Publisher
	node string
	now  func() time.Time
}

// New builds the handler.
func New(bus Publisher, node string) *Handler {
	return &Handler{bus: bus, node: node, now: time.Now}
}

const maxBodyBytes = 1 << 20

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

// ServeHTTP expects paths of the form /{key}, /{key}/{title} or
// /{key}/{title}/{body}; query parameters mirror the Bark API.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.Trim(r.URL.Path, "/")
	if key == "" || strings.HasPrefix(key, "/") {
		httpx.Error(w, http.StatusNotFound, "not_found", "expected /{key}/{title}/{body}")
		return
	}
	segs := strings.Split(key, "/")
	key = segs[0]

	title, body := "", ""
	if len(segs) > 1 {
		title = segs[1]
	}
	if len(segs) > 2 {
		body = segs[2]
	}

	q := r.URL.Query()
	if v := q.Get("title"); v != "" {
		title = v
	}
	if v := q.Get("body"); v != "" {
		body = v
	}

	tags := map[string]string{"bark_key": key}
	for _, p := range []string{"sound", "group", "copy", "url", "isArchive", "autoCopy", "badge"} {
		if v := q.Get(p); v != "" {
			tags["bark."+p] = v
		}
	}
	level := q.Get("level")

	if r.Method == http.MethodPost && (len(segs) == 1 || (title == "" && body == "")) {
		// single-segment POST: Bark JSON body form
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
		if err == nil && len(raw) > 0 {
			var jb jsonBody
			if err := json.Unmarshal(raw, &jb); err == nil {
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
	}

	if title == "" && body == "" {
		httpx.Error(w, http.StatusBadRequest, "missing_fields", "title or body required")
		return
	}
	if title == "" {
		title = "bark"
	}

	now := h.now()
	h.bus.Publish(&bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "bark",
		SourceRef: key,
		Type:      "bark.push",
		Severity:  Severity(level),
		Title:     title,
		Body:      body,
		Tags:      tags,
		DedupKey:  bellapi.AutoDedupKey("bark", "bark.push", key),
		Node:      h.node,
		FiredAt:   now,
		CreatedAt: now,
	})
	// Bark server response shape so existing clients treat it as success.
	httpx.JSON(w, http.StatusOK, map[string]any{"code": 200, "message": "success", "timestamp": now.UnixMilli()})
}
