package simple

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func zeroTime() time.Time { return time.Unix(0, 0).UTC() }

func serve(t *testing.T, payload string) (*[]string, *httptest.ResponseRecorder) {
	t.Helper()
	var ids []string
	bus := &recorder{&ids}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/simple", strings.NewReader(payload))
	New(bus, "n").ServeHTTP(rec, req)
	return &ids, rec
}

type recorder struct{ ids *[]string }

func (r *recorder) Publish(ev *bellapi.Event) { *r.ids = append(*r.ids, ev.ID) }

func TestNtfyShape(t *testing.T) {
	ids, rec := serve(t, `{"topic":"sensors","title":"Garage temp","message":"38.5C","priority":4,"tags":["thermometer","warning"]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(*ids) != 1 {
		t.Fatalf("ids = %v", *ids)
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["event_id"] == "" {
		t.Error("event_id missing in response")
	}
}

func TestGotifyShape(t *testing.T) {
	ids, rec := serve(t, `{"title":"Backup done","message":"42GB in 12m","priority":2,"extras":{"client::display":{"contentType":"text"}}}`)
	if rec.Code != http.StatusAccepted || len(*ids) != 1 {
		t.Fatalf("status=%d ids=%v", rec.Code, *ids)
	}
}

func TestSeverityPrecedence(t *testing.T) {
	now := zeroTime()
	// explicit severity beats tags beats priority
	ev := BuildEvent(now, payload{Title: "t", Severity: "error", Priority: raw("9"), Tags: raw(`["critical"]`)})
	if ev.Severity != "error" {
		t.Errorf("explicit severity must win, got %s", ev.Severity)
	}
	// severity word in tags beats priority
	ev = BuildEvent(now, payload{Title: "t", Priority: raw("9"), Tags: raw(`["critical"]`)})
	if ev.Severity != "critical" {
		t.Errorf("tag severity must beat priority, got %s", ev.Severity)
	}
	// numeric priority mapping
	for prio, want := range map[string]string{
		"1": "info", "3": "info", "4": "warning", "6": "warning", "7": "critical", "10": "critical",
	} {
		ev = BuildEvent(now, payload{Title: "t", Priority: raw(prio)})
		if ev.Severity != want {
			t.Errorf("priority %s => %s, want %s", prio, ev.Severity, want)
		}
	}
	// string priority synonyms
	for prio, want := range map[string]string{
		`"low"`: "info", `"default"`: "info", `"high"`: "warning", `"urgent"`: "critical", `"max"`: "critical",
	} {
		ev = BuildEvent(now, payload{Title: "t", Priority: raw(prio)})
		if ev.Severity != want {
			t.Errorf("priority %s => %s, want %s", prio, ev.Severity, want)
		}
	}
	// nothing set → info
	ev = BuildEvent(now, payload{Title: "t"})
	if ev.Severity != "info" {
		t.Errorf("default severity = %s", ev.Severity)
	}
}

func TestAliasesAndDedup(t *testing.T) {
	ev := BuildEvent(zeroTime(), payload{Body: "via body", SourceRef: "host-a"})
	if ev.Body != "via body" || ev.Title != "notification" {
		t.Errorf("aliases: title=%q body=%q", ev.Title, ev.Body)
	}
	if ev.DedupKey != "simple/notification/host-a" {
		t.Errorf("dedup = %s", ev.DedupKey)
	}
	ev = BuildEvent(zeroTime(), payload{Text: "via text", Topic: "mytopic"})
	if ev.Body != "via text" || ev.SourceRef != "mytopic" {
		t.Errorf("text/topic aliases: %v", ev)
	}
}

func TestValidation(t *testing.T) {
	_, rec := serve(t, `{"priority":3}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty payload must 400, got %d", rec.Code)
	}
	_, rec = serve(t, `not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json must 400, got %d", rec.Code)
	}
	rec2 := httptest.NewRecorder()
	New(&recorder{&[]string{}}, "n").ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/ingest/simple", nil))
	if rec2.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET must 405, got %d", rec2.Code)
	}
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }
