// Package alertmanager parses native Alertmanager webhook JSON
// (POST /api/ingest/alertmanager) so Prometheus/Grafana attach without
// adapters (ADR-006). One Bell event is produced per alert in the group;
// firing/resolved pair through groupKey+alertname as dedup key.
package alertmanager

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/httpx"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

const maxBodyBytes = 4 << 20 // Alertmanager groups can be large

// Handler serves POST /api/ingest/alertmanager.
type Handler struct {
	bus  Publisher
	node string
	now  func() time.Time
}

// New builds the handler.
func New(bus Publisher, node string) *Handler {
	return &Handler{bus: bus, node: node, now: time.Now}
}

type groupPayload struct {
	Status       string            `json:"status"`
	GroupKey     string            `json:"groupKey"`
	Alerts       []alertPayload    `json:"alerts"`
	CommonLabels map[string]string `json:"commonLabels"`
}

type alertPayload struct {
	Status      string            `json:"status"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      *time.Time        `json:"endsAt"`
}

// Severity maps an Alertmanager severity label to a Bell severity.
// Unknown labels default to warning (firing) / info (resolved).
func Severity(label string, resolved bool) string {
	switch label {
	case bellapi.SeverityCritical, bellapi.SeverityWarning, bellapi.SeverityInfo, bellapi.SeverityError:
		return label
	}
	if resolved {
		return bellapi.SeverityInfo
	}
	return bellapi.SeverityWarning
}

// BuildEvent converts one alert to a normalized event (exported for tests
// and future processors).
func BuildEvent(now time.Time, groupKey string, a alertPayload) *bellapi.Event {
	status := a.Status
	if status == "" {
		status = "firing"
	}
	resolved := status == "resolved"

	name := a.Labels["alertname"]
	if name == "" {
		name = "alert"
	}
	evType := "alert." + name

	severity := Severity(a.Labels["severity"], resolved)

	title := name
	if summary := a.Annotations["summary"]; summary != "" {
		title = name + ": " + summary
	}
	body := a.Annotations["description"]
	if body == "" {
		body = a.Annotations["summary"]
	}

	tags := make(map[string]string, len(a.Labels))
	for k, v := range a.Labels {
		tags[k] = v
	}

	firedAt := a.StartsAt
	if firedAt.IsZero() {
		firedAt = now
	}

	ev := &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "prometheus",
		SourceRef: a.Labels["instance"],
		Type:      evType,
		Severity:  severity,
		Title:     title,
		Body:      body,
		Tags:      tags,
		DedupKey:  "prometheus/" + groupKey + "/" + name,
		Node:      "", // set by Handler
		FiredAt:   firedAt,
		CreatedAt: now,
		RawJSON:   rawAlert(a),
	}
	if resolved {
		t := now
		if a.EndsAt != nil && !a.EndsAt.IsZero() {
			t = *a.EndsAt
		}
		ev.ResolvedAt = &t
	}
	return ev
}

func rawAlert(a alertPayload) string {
	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return string(b)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "read_body", err.Error())
		return
	}
	var g groupPayload
	if err := json.Unmarshal(body, &g); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_json", "not an Alertmanager webhook payload: "+err.Error())
		return
	}

	ids := make([]string, 0, len(g.Alerts))
	now := h.now()
	for _, a := range g.Alerts {
		ev := BuildEvent(now, g.GroupKey, a)
		ev.Node = h.node
		h.bus.Publish(ev)
		ids = append(ids, ev.ID)
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"event_ids": ids})
}
