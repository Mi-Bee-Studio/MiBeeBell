package simple

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func zeroTime() time.Time { return time.Unix(0, 0).UTC() }

func parse(t *testing.T, payload string) *bellapi.Event {
	t.Helper()
	ev, err := Parse([]byte(payload), "n", zeroTime())
	require.NoError(t, err)
	return ev
}

func TestNtfyShape(t *testing.T) {
	ev := parse(t, `{"topic":"sensors","title":"Garage temp","message":"38.5C","priority":4,"tags":["thermometer","warning"]}`)
	assert.Equal(t, "simple", ev.Source)
	assert.Equal(t, "sensors", ev.SourceRef, "ntfy topic → source_ref")
	assert.Equal(t, "Garage temp", ev.Title)
	assert.Equal(t, "38.5C", ev.Body)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity, "numeric priority 4 → warning")
	assert.Contains(t, ev.DedupKey, "sensors")
}

func TestGotifyShape(t *testing.T) {
	ev := parse(t, `{"title":"Backup done","message":"42GB in 12m","priority":2}`)
	assert.Equal(t, "Backup done", ev.Title)
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity, "numeric priority 2 → info")
}

func TestHeaderMode(t *testing.T) {
	ev, err := ParseHeaderMode("NAS down", "ping lost", "urgent", "disk,alert", "nas-topic", "n", zeroTime())
	require.NoError(t, err)
	assert.Equal(t, "NAS down", ev.Title)
	assert.Equal(t, "ping lost", ev.Body)
	assert.Equal(t, "nas-topic", ev.SourceRef)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity, "word priority urgent → critical")
	assert.Contains(t, ev.Tags, "tag_disk")

	_, err = ParseHeaderMode("", "", "1", "", "", "n", zeroTime())
	require.Error(t, err, "empty title+message must fail")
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
	_, err := Parse([]byte(`{"priority":3}`), "n", zeroTime())
	require.Error(t, err, "empty payload must fail")
	_, err = Parse([]byte(`not json`), "n", zeroTime())
	require.Error(t, err, "bad json must fail")
	_ = json.Marshal
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }
