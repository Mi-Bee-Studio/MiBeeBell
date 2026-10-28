package bark

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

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

func TestPathFormWithUnicode(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")

	// Chinese title/body arrive percent-encoded by Bark clients; Go decodes
	// r.URL.Path before we see it.
	req := httptest.NewRequest(http.MethodPost, "/mykey/客厅有人/前院逗留40秒?sound=bell&group=nvr", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.EqualValues(t, 200, resp["code"], "Bark response shape")

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "bark", ev.Source)
	assert.Equal(t, "mykey", ev.SourceRef)
	assert.Equal(t, "bark.push", ev.Type)
	assert.Equal(t, "客厅有人", ev.Title)
	assert.Equal(t, "前院逗留40秒", ev.Body)
	assert.Equal(t, "mykey", ev.Tags["bark_key"])
	assert.Equal(t, "bell", ev.Tags["bark.sound"])
	assert.Equal(t, "nvr", ev.Tags["bark.group"])
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity, "default level → info")
}

func TestJSONBodyForm(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")

	body := `{"title":"磁盘将满","body":"/dev/sda1 91%","level":"critical","sound":"alarm","autoCopy":true}`
	req := httptest.NewRequest(http.MethodPost, "/naskey", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "磁盘将满", ev.Title)
	assert.Equal(t, "/dev/sda1 91%", ev.Body)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity)
	assert.Equal(t, "alarm", ev.Tags["bark.sound"])
}

func TestJSONBodyOverridesEmptyPathTitle(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")
	// two-segment path with empty title → JSON body fills in
	req := httptest.NewRequest(http.MethodPost, "/k2/", bytes.NewBufferString(`{"title":"t","body":"b","level":"timeSensitive"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "t", ev.Title)
	assert.Equal(t, bellapi.SeverityError, ev.Severity, "timeSensitive → error")
}

func TestGetQueryForm(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")
	req := httptest.NewRequest(http.MethodGet, "/k3?title=hello&body=world&level=active", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	ev := rec.last()
	require.NotNil(t, ev)
	assert.Equal(t, "hello", ev.Title)
	assert.Equal(t, "world", ev.Body)
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity)
}

func TestMissingTitleAndBody(t *testing.T) {
	rec := &recorder{}
	h := New(rec, "bell-a")
	req := httptest.NewRequest(http.MethodPost, "/k4", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Nil(t, rec.last())
}

func TestSeverityMapping(t *testing.T) {
	assert.Equal(t, bellapi.SeverityCritical, Severity("critical"))
	assert.Equal(t, bellapi.SeverityError, Severity("timeSensitive"))
	assert.Equal(t, bellapi.SeverityInfo, Severity("active"))
	assert.Equal(t, bellapi.SeverityInfo, Severity(""))
}
