package bark

import (
	"net/url"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, in Input) *bellapi.Event {
	t.Helper()
	ev, err := Parse(in, "bell-a", time.Unix(0, 0).UTC())
	require.NoError(t, err)
	return ev
}

func TestPathForm(t *testing.T) {
	// Bark clients percent-encode title/body; the HTTP layer decodes the
	// path before Parse sees it, so tests pass decoded segments.
	ev := parse(t, Input{
		Key:   "mykey",
		Segs:  []string{"客厅有人", "前院逗留40秒"},
		Query: url.Values{"sound": {"bell"}, "group": {"nvr"}},
	})
	assert.Equal(t, "bark", ev.Source)
	assert.Equal(t, "mykey", ev.SourceRef, "the key is the sender identity")
	assert.Equal(t, "bark.push", ev.Type)
	assert.Equal(t, "客厅有人", ev.Title)
	assert.Equal(t, "前院逗留40秒", ev.Body)
	assert.Equal(t, "bell", ev.Tags["bark.sound"])
	assert.Equal(t, "nvr", ev.Tags["bark.group"])
	assert.NotContains(t, ev.Tags, "bark_key", "the credential (key/token) must not leak into tags")
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity, "default level → info")
}

func TestJSONBodyForm(t *testing.T) {
	ev := parse(t, Input{
		Key:  "naskey",
		Body: []byte(`{"title":"磁盘将满","body":"/dev/sda1 91%","level":"critical","sound":"alarm","autoCopy":true}`),
	})
	assert.Equal(t, "磁盘将满", ev.Title)
	assert.Equal(t, "/dev/sda1 91%", ev.Body)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity)
	assert.Equal(t, "alarm", ev.Tags["bark.sound"])
}

func TestJSONBodyOverridesEmptyPathTitle(t *testing.T) {
	// two-segment path with empty title → JSON body fills in
	ev := parse(t, Input{
		Key:  "k2",
		Segs: []string{""},
		Body: []byte(`{"title":"t","body":"b","level":"timeSensitive"}`),
	})
	assert.Equal(t, "t", ev.Title)
	assert.Equal(t, bellapi.SeverityError, ev.Severity, "timeSensitive → error")
}

func TestGetQueryForm(t *testing.T) {
	ev := parse(t, Input{Key: "k3", Query: url.Values{"title": {"hello"}, "body": {"world"}, "level": {"active"}}})
	assert.Equal(t, "hello", ev.Title)
	assert.Equal(t, "world", ev.Body)
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity)
}

func TestMissingTitleAndBody(t *testing.T) {
	_, err := Parse(Input{Key: "k4"}, "bell-a", time.Now())
	assert.Error(t, err)
}

func TestSeverityMapping(t *testing.T) {
	assert.Equal(t, bellapi.SeverityCritical, Severity("critical"))
	assert.Equal(t, bellapi.SeverityError, Severity("timeSensitive"))
	assert.Equal(t, bellapi.SeverityInfo, Severity("active"))
	assert.Equal(t, bellapi.SeverityInfo, Severity(""))
}
