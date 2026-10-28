package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEvent() *bellapi.Event {
	return &bellapi.Event{Source: "mibee-nvr", SourceRef: "cam-1", Type: "device_lost",
		Severity: "error", Title: "失联", Body: "原始正文",
		Tags: map[string]string{"camera_name": "权威值"}, DedupKey: "dk"}
}

func TestHTTPEnricherAppliesTagsAndSummary(t *testing.T) {
	var gotReq map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "Bearer tk", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotReq))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tags":{"zone":"living","camera_name":"覆盖尝试"},"summary":"外部标注：客厅摄像头离线"}`))
	}))
	defer srv.Close()

	e := NewHTTPEnricher(EnricherConfig{Name: "tagger", URL: srv.URL,
		Headers: map[string]string{"Authorization": "Bearer tk"}, Timeout: 2 * time.Second})
	assert.Equal(t, "http_enrich/tagger", e.Name())
	assert.Equal(t, bellapi.StagePreDispatch, e.Stage())

	ev := newEvent()
	d, err := e.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Modified)

	assert.Equal(t, "living", ev.Tags["zone"], "new tag added")
	assert.Equal(t, "权威值", ev.Tags["camera_name"], "enrichment never overwrites event tags")
	assert.True(t, strings.HasPrefix(ev.Body, "外部标注："), "summary prepends to body")
	assert.Contains(t, ev.Body, "原始正文", "original body kept")

	assert.Equal(t, "mibee-nvr", gotReq["source"])
	assert.Equal(t, "cam-1", gotReq["source_ref"])
	assert.Equal(t, "dk", gotReq["dedup_key"])
}

func TestHTTPEnricherFailOpenOnErrors(t *testing.T) {
	cases := []struct {
		name string
		srv  *httptest.Server
	}{
		{"5xx", httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))},
		{"bad json", httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{nope`))
		}))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer tc.srv.Close()
			e := NewHTTPEnricher(EnricherConfig{Name: "x", URL: tc.srv.URL, Timeout: 2 * time.Second})
			ev := newEvent()
			d, err := e.Process(context.Background(), ev, nil)
			assert.Error(t, err, "error surfaces for the runner to log")
			assert.False(t, d.Drop)
			assert.False(t, d.Notify)
			assert.False(t, d.Modified)
			assert.Equal(t, "原始正文", ev.Body, "event untouched on failure")
		})
	}

	// timeout: slow server, 100ms budget
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(500 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer slow.Close()
	e := NewHTTPEnricher(EnricherConfig{Name: "slow", URL: slow.URL, Timeout: 100 * time.Millisecond})
	ev := newEvent()
	start := time.Now()
	d, err := e.Process(context.Background(), ev, nil)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 450*time.Millisecond, "client timeout enforced")
	assert.False(t, d.Modified)
}

func TestHTTPEnricherNoopResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	e := NewHTTPEnricher(EnricherConfig{Name: "noop", URL: srv.URL, Timeout: time.Second})
	ev := newEvent()
	d, err := e.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.False(t, d.Modified, "nothing to apply")
}
