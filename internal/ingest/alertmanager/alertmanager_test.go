package alertmanager

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recorder struct {
	mu     sync.Mutex
	events []*bellapi.Event
}

func (r *recorder) Publish(ev *bellapi.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recorder) all() []*bellapi.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*bellapi.Event(nil), r.events...)
}

const firingPayload = `{
  "version": "4",
  "status": "firing",
  "receiver": "bell",
  "groupKey": "{}:{alertname=\"HighCPU\"}",
  "commonLabels": {"alertname": "HighCPU", "severity": "critical"},
  "alerts": [
    {
      "status": "firing",
      "labels": {"alertname": "HighCPU", "severity": "critical", "instance": "192.0.2.5:9100"},
      "annotations": {"summary": "CPU 高于 90%", "description": "node5 CPU 95% 持续 5 分钟"},
      "startsAt": "2026-10-23T01:02:03Z"
    },
    {
      "status": "firing",
      "labels": {"alertname": "HighCPU", "instance": "192.0.2.6:9100"},
      "annotations": {"summary": "CPU 高于 90%"},
      "startsAt": "2026-10-23T01:02:04Z"
    }
  ]
}`

const resolvedPayload = `{
  "version": "4",
  "status": "resolved",
  "groupKey": "{}:{alertname=\"HighCPU\"}",
  "alerts": [
    {
      "status": "resolved",
      "labels": {"alertname": "HighCPU", "severity": "critical", "instance": "192.0.2.5:9100"},
      "annotations": {"summary": "CPU 高于 90%"},
      "startsAt": "2026-10-23T01:02:03Z",
      "endsAt": "2026-10-23T01:10:00Z"
    }
  ]
}`

func TestFiringGroupProducesOneEventPerAlert(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/alertmanager", bytes.NewBufferString(firingPayload))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	require.Equal(t, http.StatusAccepted, w.Code)
	events := rec.all()
	require.Len(t, events, 2)

	first := events[0]
	assert.Equal(t, "prometheus", first.Source)
	assert.Equal(t, "alert.HighCPU", first.Type)
	assert.Equal(t, bellapi.SeverityCritical, first.Severity, "explicit severity label respected")
	assert.Equal(t, "192.0.2.5:9100", first.SourceRef)
	assert.Equal(t, "HighCPU: CPU 高于 90%", first.Title)
	assert.Equal(t, "node5 CPU 95% 持续 5 分钟", first.Body)
	assert.Equal(t, "prometheus/{}:{alertname=\"HighCPU\"}/HighCPU", first.DedupKey)
	assert.Equal(t, "bell-a", first.Node)
	assert.False(t, first.IsResolved())
	assert.Equal(t, "critical", first.Tags["severity"])

	second := events[1]
	assert.Equal(t, bellapi.SeverityWarning, second.Severity, "no severity label → warning")
	assert.Equal(t, "CPU 高于 90%", second.Body, "falls back to summary as body")
}

func TestResolvedPairsByDedupKey(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")

	firing := httptest.NewRequest(http.MethodPost, "/api/ingest/alertmanager", bytes.NewBufferString(firingPayload))
	h.ServeHTTP(httptest.NewRecorder(), firing)
	resolved := httptest.NewRequest(http.MethodPost, "/api/ingest/alertmanager", bytes.NewBufferString(resolvedPayload))
	h.ServeHTTP(httptest.NewRecorder(), resolved)

	events := rec.all()
	require.Len(t, events, 3)
	last := events[2]
	assert.True(t, last.IsResolved())
	assert.Equal(t, events[0].DedupKey, last.DedupKey, "resolved pairs with firing via groupKey+alertname")
	assert.Equal(t, bellapi.SeverityCritical, last.Severity, "explicit severity label respected even when resolved")
}

func TestSeverityMapping(t *testing.T) {
	assert.Equal(t, bellapi.SeverityCritical, Severity("critical", false))
	assert.Equal(t, bellapi.SeverityError, Severity("error", false))
	assert.Equal(t, bellapi.SeverityWarning, Severity("page", false), "unknown firing → warning")
	assert.Equal(t, bellapi.SeverityInfo, Severity("page", true), "unknown resolved → info")
}

func TestErrors(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")

	req := httptest.NewRequest(http.MethodGet, "/api/ingest/alertmanager", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/ingest/alertmanager", bytes.NewBufferString(`nope`))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	assert.Empty(t, rec.all())
}

func TestBuildEventEndsAtFallback(t *testing.T) {
	now := time.Now()
	ev := BuildEvent(now, "g", alertPayload{Status: "resolved", Labels: map[string]string{"alertname": "X"}})
	require.NotNil(t, ev.ResolvedAt)
	assert.Equal(t, now.UnixMilli(), ev.ResolvedAt.UnixMilli(), "no endsAt → now")

	ends := now.Add(-time.Minute)
	ev = BuildEvent(now, "g", alertPayload{
		Status: "resolved",
		Labels: map[string]string{"alertname": "X"},
		EndsAt: &ends,
	})
	require.NotNil(t, ev.ResolvedAt)
	assert.Equal(t, ends.UnixMilli(), ev.ResolvedAt.UnixMilli())
}
