// Package pagerduty parses native PagerDuty Events API v2 JSON (the payload
// shape of events.pagerduty.com/v2/enqueue) so the vast ecosystem of tools
// with a built-in "send to PagerDuty" option attaches by changing one URL
// (issue #5). trigger/resolve pair through dedup_key; acknowledge is
// recorded as a tagged low-noise event. Formerly the standalone
// /api/ingest/pagerduty endpoint, now a parse library for the universal
// /hook entry (protocol key "pagerduty").
package pagerduty

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps a PD event payload (one event per request, 1 MiB is
// generous).
const MaxBodyBytes = 1 << 20

type eventPayload struct {
	RoutingKey  string `json:"routing_key"`
	DedupKey    string `json:"dedup_key"`
	EventAction string `json:"event_action"`
	Payload     struct {
		Summary       string         `json:"summary"`
		Source        string         `json:"source"`
		Severity      string         `json:"severity"`
		Timestamp     string         `json:"timestamp"`
		Component     string         `json:"component"`
		Group         string         `json:"group"`
		Class         string         `json:"class"`
		CustomDetails map[string]any `json:"custom_details"`
	} `json:"payload"`
	Images []struct {
		Src string `json:"src"`
	} `json:"images"`
}

// Severity maps a PD severity to a Bell severity; the vocabularies coincide
// (critical/error/warning/info), anything else defaults to warning.
func Severity(s string) string {
	switch s {
	case bellapi.SeverityCritical, bellapi.SeverityError,
		bellapi.SeverityWarning, bellapi.SeverityInfo:
		return s
	}
	return bellapi.SeverityWarning
}

// BuildEvent converts one PD event to a normalized Bell event (exported for
// tests and future processors).
func BuildEvent(now time.Time, e eventPayload) *bellapi.Event {
	resolved := e.EventAction == "resolve"
	ack := e.EventAction == "acknowledge"

	sev := Severity(e.Payload.Severity)
	if resolved {
		sev = bellapi.SeverityInfo
	}

	title := e.Payload.Summary
	if title == "" {
		title = "pagerduty event"
	}
	evType := "pd." + e.EventAction
	body := e.Payload.Summary
	for _, line := range [][2]string{
		{"source", e.Payload.Source},
		{"component", e.Payload.Component},
		{"class", e.Payload.Class},
		{"timestamp", e.Payload.Timestamp},
	} {
		if line[1] != "" {
			body += "\n" + line[0] + ": " + line[1]
		}
	}

	tags := map[string]string{"pd_action": e.EventAction}
	if e.Payload.Group != "" {
		tags["pd_group"] = e.Payload.Group
	}
	for k, v := range e.Payload.CustomDetails {
		if s, ok := v.(string); ok {
			tags["pd_detail_"+k] = s
		} else if v != nil {
			tags["pd_detail_"+k] = fmt.Sprintf("%v", v)
		}
	}

	dedup := e.DedupKey
	if dedup == "" {
		dedup = e.RoutingKey + "/" + title
	}

	var snapshotURL string
	if len(e.Images) > 0 {
		snapshotURL = e.Images[0].Src
	}

	ev := &bellapi.Event{
		ID:          bellapi.NewEventID(),
		Source:      "pagerduty",
		SourceRef:   e.Payload.Source,
		Type:        evType,
		Severity:    sev,
		Title:       title,
		Body:        body,
		Tags:        tags,
		DedupKey:    "pagerduty/" + dedup,
		Node:        "",
		FiredAt:     now,
		CreatedAt:   now,
		SnapshotURL: snapshotURL,
	}
	if ack {
		// Acknowledge is a human workstream signal, not a new page: record it
		// visibly but keep it out of the noisy tiers.
		ev.Severity = bellapi.SeverityInfo
	}
	if resolved {
		t := now
		ev.ResolvedAt = &t
	}
	if raw, err := json.Marshal(e); err == nil {
		ev.RawJSON = string(raw)
	}
	return ev
}

// Parse decodes a native PD Events v2 body into a normalized event
// (exported for the universal /hook entry); validation mirrors the PD
// contract: event_action required, payload.summary required for trigger.
func Parse(raw []byte, node string, now time.Time) (*bellapi.Event, string, error) {
	var e eventPayload
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, "", err
	}
	switch e.EventAction {
	case "trigger", "resolve", "acknowledge":
	case "":
		return nil, "", errMissingAction
	default:
		return nil, "", fmt.Errorf("unknown event_action: %s", e.EventAction)
	}
	if e.Payload.Summary == "" && e.EventAction == "trigger" {
		return nil, "", errMissingSummary
	}
	ev := BuildEvent(now, e)
	ev.Node = node
	return ev, e.DedupKey, nil
}

var (
	errMissingAction  = errPD{"event_action is required (trigger|resolve|acknowledge)"}
	errMissingSummary = errPD{"payload.summary is required for trigger"}
)

type errPD struct{ msg string }

func (e errPD) Error() string { return e.msg }
