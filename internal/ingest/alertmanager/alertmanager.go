// Package alertmanager parses native Alertmanager webhook JSON so
// Prometheus/Grafana attach without adapters (ADR-006). One Bell event is
// produced per alert in the group; firing/resolved pair through
// groupKey+alertname as dedup key. Formerly the standalone
// /api/ingest/alertmanager endpoint, now a parse library for the universal
// /hook entry (protocol key "alertmanager").
package alertmanager

import (
	"encoding/json"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps an Alertmanager group payload (groups can be large).
const MaxBodyBytes = 4 << 20

// Parse decodes a native Alertmanager webhook body into one normalized
// event per alert in the group (exported for the universal /hook entry).
// An empty alerts array is valid and yields no events.
func Parse(raw []byte, node string, now time.Time) ([]*bellapi.Event, error) {
	var g groupPayload
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	events := make([]*bellapi.Event, 0, len(g.Alerts))
	for _, a := range g.Alerts {
		ev := BuildEvent(now, g.GroupKey, a)
		ev.Node = node
		events = append(events, ev)
	}
	return events, nil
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
