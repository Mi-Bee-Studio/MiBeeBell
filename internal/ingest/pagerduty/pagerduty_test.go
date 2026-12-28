package pagerduty

import (
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, payload string) (*bellapi.Event, string) {
	t.Helper()
	ev, dedupKey, err := Parse([]byte(payload), "node1", time.Unix(0, 0).UTC())
	require.NoError(t, err)
	return ev, dedupKey
}

var triggerPayload = `{
  "routing_key": "rk123",
  "dedup_key": "db-disk-90",
  "event_action": "trigger",
  "payload": {
    "summary": "Disk usage above 90%",
    "source": "db-server-1",
    "severity": "critical",
    "timestamp": "2026-10-28T08:00:00Z",
    "component": "disk",
    "group": "prod",
    "custom_details": {"device": "/dev/sda1", "pct": 91.5}
  },
  "images": [{"src": "https://example.com/chart.png"}]
}`

func TestTriggerMapping(t *testing.T) {
	ev, dedupKey := parse(t, triggerPayload)
	if dedupKey != "db-disk-90" {
		t.Errorf("returned dedup_key = %s", dedupKey)
	}
	if ev.Source != "pagerduty" || ev.Type != "pd.trigger" {
		t.Errorf("source/type = %s/%s", ev.Source, ev.Type)
	}
	if ev.Severity != "critical" {
		t.Errorf("severity = %s", ev.Severity)
	}
	if ev.Title != "Disk usage above 90%" {
		t.Errorf("title = %s", ev.Title)
	}
	if ev.SourceRef != "db-server-1" {
		t.Errorf("source_ref = %s", ev.SourceRef)
	}
	if ev.DedupKey != "pagerduty/db-disk-90" {
		t.Errorf("dedup key = %s", ev.DedupKey)
	}
	if ev.SnapshotURL != "https://example.com/chart.png" {
		t.Errorf("snapshot url = %s", ev.SnapshotURL)
	}
	if ev.Tags["pd_detail_device"] != "/dev/sda1" || ev.Tags["pd_detail_pct"] != "91.5" {
		t.Errorf("custom details tags = %v", ev.Tags)
	}
	if ev.Tags["pd_group"] != "prod" || ev.Tags["pd_action"] != "trigger" {
		t.Errorf("meta tags = %v", ev.Tags)
	}
	if ev.ResolvedAt != nil {
		t.Error("trigger must not be resolved")
	}
	if !strings.Contains(ev.Body, "component: disk") {
		t.Errorf("body = %q", ev.Body)
	}
}

func TestResolvePairsWithTrigger(t *testing.T) {
	ev, _ := parse(t, `{"routing_key":"rk123","dedup_key":"db-disk-90",
		"event_action":"resolve","payload":{"summary":"Disk usage back to normal","source":"db-server-1","severity":"critical"}}`)
	if ev.ResolvedAt == nil {
		t.Error("resolve must set ResolvedAt")
	}
	if ev.Severity != "info" {
		t.Errorf("resolved severity = %s", ev.Severity)
	}
	if ev.DedupKey != "pagerduty/db-disk-90" {
		t.Errorf("dedup key must pair with trigger, got %s", ev.DedupKey)
	}
}

func TestAcknowledgeIsInfoTagged(t *testing.T) {
	ev, _ := parse(t, `{"routing_key":"rk","dedup_key":"x","event_action":"acknowledge",
		"payload":{"summary":"someone is on it","severity":"critical"}}`)
	if ev.Severity != "info" {
		t.Errorf("ack severity = %s, want info (visible but not noisy)", ev.Severity)
	}
	if ev.Tags["pd_action"] != "acknowledge" {
		t.Errorf("tags = %v", ev.Tags)
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name, payload, wantErr string
	}{
		{"missing action", `{"payload":{"summary":"x"}}`, "event_action is required"},
		{"bad action", `{"event_action":"explode","payload":{"summary":"x"}}`, "unknown event_action"},
		{"missing summary on trigger", `{"event_action":"trigger","payload":{"source":"s"}}`, "payload.summary is required"},
		{"not json", `nonsense`, "invalid character"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Parse([]byte(tc.payload), "node1", time.Now())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestBuildEventSyntheticDedupAndSeverityDefault(t *testing.T) {
	now := time.Now()
	ev := BuildEvent(now, eventPayload{EventAction: "trigger", Payload: struct {
		Summary       string         `json:"summary"`
		Source        string         `json:"source"`
		Severity      string         `json:"severity"`
		Timestamp     string         `json:"timestamp"`
		Component     string         `json:"component"`
		Group         string         `json:"group"`
		Class         string         `json:"class"`
		CustomDetails map[string]any `json:"custom_details"`
	}{Summary: "weird severity", Source: "s", Severity: "catastrophic"}})
	if ev.Severity != "warning" {
		t.Errorf("unknown PD severity must default to warning, got %s", ev.Severity)
	}
	if ev.DedupKey != "pagerduty//weird severity" {
		t.Errorf("synthetic dedup key = %q", ev.DedupKey)
	}
}
