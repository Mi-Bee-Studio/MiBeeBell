package grafana

import (
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, payload string) *bellapi.Event {
	t.Helper()
	ev, err := Parse([]byte(payload), "n", time.Unix(0, 0).UTC())
	require.NoError(t, err)
	return ev
}

const unifiedFiring = `{
  "receiver": "MiBeeBell",
  "status": "firing",
  "alertUid": "uid-42",
  "orgName": "Main Org",
  "title": "[FIRING:1] High memory (web-1)",
  "message": "Memory usage is 93%",
  "ruleTitle": "High memory",
  "ruleId": 7,
  "ruleUrl": "https://grafana.example/a/rule",
  "ruleTags": {"team": "ops", "severity": "critical"},
  "evalMatches": [{"value": 93.4, "metric": "mem_pct", "tags": {"host": "web-1"}}],
  "imageUrl": "https://grafana.example/render.png"
}`

func TestUnifiedFiring(t *testing.T) {
	ev := parse(t, unifiedFiring)
	if ev.Source != "grafana" || ev.Severity != "critical" {
		t.Errorf("source/severity = %s/%s", ev.Source, ev.Severity)
	}
	if ev.DedupKey != "grafana/uid-42" {
		t.Errorf("dedup = %s", ev.DedupKey)
	}
	if ev.SnapshotURL != "https://grafana.example/render.png" {
		t.Errorf("snapshot = %s", ev.SnapshotURL)
	}
	if !strings.Contains(ev.Body, "mem_pct = 93.4") {
		t.Errorf("evalMatches in body: %q", ev.Body)
	}
	if ev.Tags["grafana_org"] != "Main Org" || ev.Tags["team"] != "ops" {
		t.Errorf("tags = %v", ev.Tags)
	}
	if ev.ResolvedAt != nil {
		t.Error("firing must not be resolved")
	}
}

func TestUnifiedResolvedPairs(t *testing.T) {
	ev := parse(t, `{"status":"resolved","alertUid":"uid-42","ruleTitle":"High memory","message":"ok"}`)
	if ev.ResolvedAt == nil {
		t.Error("resolved must set ResolvedAt")
	}
	if ev.DedupKey != "grafana/uid-42" {
		t.Errorf("dedup must pair with firing, got %s", ev.DedupKey)
	}
	if ev.Severity != "info" {
		t.Errorf("resolved severity = %s", ev.Severity)
	}
}

func TestLegacyDashboardAlert(t *testing.T) {
	ev := parse(t, `{"title":"Panel alert","ruleId":3,"ruleName":"CPU high","state":"alerting",
		"evalMatches":[{"value":9.1,"metric":"cpu"}],"imageUrl":"https://g/img.png"}`)
	if ev.Severity != "error" {
		t.Errorf("legacy alerting state must map to error, got %s", ev.Severity)
	}
	if ev.DedupKey != "grafana/3" {
		t.Errorf("legacy dedup by ruleId = %s", ev.DedupKey)
	}
}

func TestSeverityMatrix(t *testing.T) {
	cases := []struct {
		status, state string
		tags          map[string]string
		want          string
	}{
		{"firing", "", nil, "error"},
		{"", "alerting", nil, "error"},
		{"", "no_data", nil, "warning"},
		{"", "execution_error", nil, "warning"},
		{"", "pending", nil, "info"},
		{"firing", "", map[string]string{"severity": "warning"}, "warning"},
		{"firing", "", map[string]string{"severity": "bogus"}, "error"},
	}
	for _, c := range cases {
		if got := Severity(c.status, c.state, c.tags); got != c.want {
			t.Errorf("Severity(%q,%q,%v) = %s, want %s", c.status, c.state, c.tags, got, c.want)
		}
	}
}

func TestValidation(t *testing.T) {
	_, err := Parse([]byte(`{"orgId":1}`), "n", time.Now())
	require.Error(t, err, "empty payload must fail")
	_, err = Parse([]byte(`nope`), "n", time.Now())
	require.Error(t, err, "bad json must fail")
}
