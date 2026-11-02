package webhook

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func (r *recorder) last() *bellapi.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		return nil
	}
	return r.events[len(r.events)-1]
}

func newTestHandler() (*Handler, *recorder) {
	rec := &recorder{}
	reg := NewRegistry()
	reg.Replace(map[string]string{"tok-steward": "mibee-steward", "tok-bare": ""})
	return New(reg, rec, "bell-a"), rec
}

func TestWebhookHappyPath(t *testing.T) {
	h, rec := newTestHandler()
	body := `{"type":"device_lost","severity":"warning","title":"客厅摄像头离线",
		"body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom","tags":{"zone":"home"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/tok-steward", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	require.Equal(t, http.StatusAccepted, w.Code)
	var resp struct {
		EventID string `json:"event_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.EventID)

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "mibee-steward", ev.Source)
	assert.Equal(t, "device_lost", ev.Type)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity)
	assert.Equal(t, "cam-livingroom", ev.SourceRef)
	assert.Equal(t, "mibee-steward/device_lost/cam-livingroom", ev.DedupKey)
	assert.Equal(t, "bell-a", ev.Node)
	assert.False(t, ev.IsResolved())
	assert.Equal(t, resp.EventID, ev.ID)
	assert.NotEmpty(t, ev.RawJSON)
}

func TestWebhookDefaults(t *testing.T) {
	h, rec := newTestHandler()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/tok-bare",
		bytes.NewBufferString(`{"title":"just a title"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "custom", ev.Source, "empty bound source falls back")
	assert.Equal(t, "custom", ev.Type)
	assert.Equal(t, "just a title", ev.Title)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity, "default severity")
}

func TestWebhookResolved(t *testing.T) {
	h, rec := newTestHandler()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/tok-steward",
		bytes.NewBufferString(`{"type":"device_recovered","title":"back","resolved":true,"source_ref":"cam-1"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.True(t, rec.last().IsResolved())
}

func TestWebhookExplicitDedupKey(t *testing.T) {
	h, rec := newTestHandler()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/tok-steward",
		bytes.NewBufferString(`{"type":"x","title":"t","dedup_key":"prom/grp/1"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "prom/grp/1", rec.last().DedupKey)
}

func TestWebhookErrors(t *testing.T) {
	h, rec := newTestHandler()

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"method not allowed", http.MethodGet, "/api/ingest/webhook/tok-steward", "", http.StatusMethodNotAllowed},
		{"unknown token", http.MethodPost, "/api/ingest/webhook/nope", `{}`, http.StatusNotFound},
		{"bad json", http.MethodPost, "/api/ingest/webhook/tok-steward", `{`, http.StatusBadRequest},
		{"missing title/type", http.MethodPost, "/api/ingest/webhook/tok-steward", `{}`, http.StatusBadRequest},
		{"bad severity", http.MethodPost, "/api/ingest/webhook/tok-steward", `{"title":"t","severity":"banana"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			assert.Equal(t, tc.want, w.Code)
		})
	}
	assert.Empty(t, rec.events, "no event published on errors")
}

// TestSeveritySynonyms pins the tolerance table (issue #5): exact vocab
// passes through, industry synonyms map, garbage still 400s.
func TestSeveritySynonyms(t *testing.T) {
	cases := []struct{ in, want string }{
		{"critical", "critical"}, {"CRIT", "critical"}, {" fatal ", "critical"},
		{"down", "critical"}, {"SEV1", "critical"}, {"disaster", "critical"},
		{"err", "error"}, {"fail", "error"}, {"major", "error"}, {"high", "error"},
		{"warn", "warning"}, {"WARN", "warning"}, {"degraded", "warning"}, {"medium", "warning"},
		{"info", "info"}, {"ok", "info"}, {"up", "info"}, {"debug", "info"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeSeverity(tc.in); got != tc.want {
			t.Errorf("normalizeSeverity(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := normalizeSeverity("banana"); got != "" {
		t.Errorf("unknown must stay empty, got %q", got)
	}
}

func TestWebhookSynonymSeverityAccepted(t *testing.T) {
	reg := NewRegistry()
	reg.Replace(map[string]string{"t": "src"})
	h := New(reg, &recorder{}, "n")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/t",
		strings.NewReader(`{"type":"down_check","severity":"down"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
}

// ADR-034 hot registry: token add/remove takes effect on the running
// handler without any rebuild (management API mutates the same Registry).
func TestHotRegistryAddRemove(t *testing.T) {
	reg := NewRegistry()
	reg.Add("hot-tok", "mibee-steward")
	rec := &recorder{}
	h := New(reg, rec, "n")

	// bad body with a valid token → 400 (token accepted, body rejected)
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/hot-tok", strings.NewReader("{not json"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// remove → unknown token, immediately
	reg.Remove("hot-tok")
	req2 := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/hot-tok", strings.NewReader("{not json"))
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusNotFound, w2.Code, "删除即时生效")

	// re-add with a new source → accepted again
	reg.Add("hot-tok", "mibee-nvr")
	req3 := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/hot-tok", strings.NewReader("{not json"))
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req3)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Equal(t, 1, reg.Len())
}

// Rate limiting (ADR-034 hardening): burst passes, over-burst 429s, the
// bucket refills with time — a leaked token cannot flood the pipeline.
func TestIngestRateLimit(t *testing.T) {
	reg := NewRegistry()
	reg.Add("flood-tok", "mibee-steward")
	rec := &recorder{}
	h := New(reg, rec, "n")
	base := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return base } // frozen: no refill during the burst

	ok202, limited429 := 0, 0
	body := `{"type":"t","title":"x"}`
	for i := 0; i < rateBurst+25; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/flood-tok", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		switch w.Code {
		case http.StatusAccepted:
			ok202++
		case http.StatusTooManyRequests:
			limited429++
		}
	}
	assert.Equal(t, rateBurst, ok202, "burst 全放行")
	assert.Equal(t, 25, limited429, "超突发一律 429")

	// time passes -> the bucket refills and accepts again
	base2 := base.Add(2 * time.Second)
	h.now = func() time.Time { return base2 }
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/flood-tok", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusAccepted, w.Code, "回填后恢复放行")

	// independent tokens do not share a bucket
	reg.Add("other-tok", "mibee-nvr")
	req2 := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/other-tok", strings.NewReader(body))
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusAccepted, w2.Code)
}
