package pagerduty

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type captureBus struct{ events []*bellapi.Event }

func (b *captureBus) Publish(ev *bellapi.Event) { b.events = append(b.events, ev) }

func serve(t *testing.T, payload string) (*captureBus, *httptest.ResponseRecorder) {
	t.Helper()
	bus := &captureBus{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/pagerduty", strings.NewReader(payload))
	New(bus, "node1").ServeHTTP(rec, req)
	return bus, rec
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
	bus, rec := serve(t, triggerPayload)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["status"] != "success" || resp["dedup_key"] != "db-disk-90" {
		t.Errorf("pd-compatible response shape wrong: %v", resp)
	}
	if len(bus.events) != 1 {
		t.Fatalf("events = %d", len(bus.events))
	}
	ev := bus.events[0]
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
	bus, rec := serve(t, `{"routing_key":"rk123","dedup_key":"db-disk-90",
		"event_action":"resolve","payload":{"summary":"Disk usage back to normal","source":"db-server-1","severity":"critical"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rec.Code)
	}
	ev := bus.events[0]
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
	bus, _ := serve(t, `{"routing_key":"rk","dedup_key":"x","event_action":"acknowledge",
		"payload":{"summary":"someone is on it","severity":"critical"}}`)
	ev := bus.events[0]
	if ev.Severity != "info" {
		t.Errorf("ack severity = %s, want info (visible but not noisy)", ev.Severity)
	}
	if ev.Tags["pd_action"] != "acknowledge" {
		t.Errorf("tags = %v", ev.Tags)
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name, payload, code string
	}{
		{"missing action", `{"payload":{"summary":"x"}}`, "missing_action"},
		{"bad action", `{"event_action":"explode","payload":{"summary":"x"}}`, "bad_action"},
		{"missing summary on trigger", `{"event_action":"trigger","payload":{"source":"s"}}`, "missing_summary"},
		{"not json", `nonsense`, "bad_json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rec := serve(t, tc.payload)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			var e struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			if e.Error.Code != tc.code {
				t.Errorf("code = %s, want %s", e.Error.Code, tc.code)
			}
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
	_ = context.Background()
}
