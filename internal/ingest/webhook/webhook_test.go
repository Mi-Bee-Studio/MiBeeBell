package webhook

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeEnvelopeHappyPath(t *testing.T) {
	now := time.UnixMilli(1767000000000)
	body := `{"type":"device_lost","severity":"warning","title":"客厅摄像头离线",
		"body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom","tags":{"zone":"home"}}`
	ev, err := DecodeEnvelope([]byte(body), "mibee-steward", "bell-a", now)
	require.NoError(t, err)
	assert.NotEmpty(t, ev.ID)
	assert.Equal(t, "mibee-steward", ev.Source)
	assert.Equal(t, "device_lost", ev.Type)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity)
	assert.Equal(t, "cam-livingroom", ev.SourceRef)
	assert.Equal(t, "mibee-steward/device_lost/cam-livingroom", ev.DedupKey)
	assert.Equal(t, "bell-a", ev.Node)
	assert.False(t, ev.IsResolved())
	assert.Equal(t, now.UnixMilli(), ev.FiredAt.UnixMilli())
	assert.NotEmpty(t, ev.RawJSON)
}

func TestDecodeEnvelopeDefaults(t *testing.T) {
	ev, err := DecodeEnvelope([]byte(`{"title":"just a title"}`), "custom", "n", time.Now())
	require.NoError(t, err)
	assert.Equal(t, "custom", ev.Source)
	assert.Equal(t, "custom", ev.Type)
	assert.Equal(t, "just a title", ev.Title)
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity)
}

func TestDecodeEnvelopeResolvedAndDedupAndLang(t *testing.T) {
	ev, err := DecodeEnvelope([]byte(`{"type":"device_recovered","title":"back","resolved":true,"source_ref":"cam-1","dedup_key":"prom/grp/1","lang":"en-US"}`), "src", "n", time.Now())
	require.NoError(t, err)
	assert.True(t, ev.IsResolved())
	assert.Equal(t, "prom/grp/1", ev.DedupKey)
	assert.Equal(t, "en-US", ev.Lang)
}

func TestDecodeEnvelopeErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		code string
	}{
		{"bad json", `{`, "bad_json"},
		{"missing title/type", `{}`, "missing_fields"},
		{"bad severity", `{"title":"t","severity":"banana"}`, "bad_severity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeEnvelope([]byte(tc.body), "s", "n", time.Now())
			var se *StatusError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, http.StatusBadRequest, se.Status)
			assert.Equal(t, tc.code, se.Code)
		})
	}
}

func TestDecodeEnvelopeSynonymSeverityAccepted(t *testing.T) {
	ev, err := DecodeEnvelope([]byte(`{"type":"down_check","severity":"down"}`), "s", "n", time.Now())
	require.NoError(t, err)
	assert.Equal(t, bellapi.SeverityCritical, ev.Severity)
}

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
		if got := NormalizeSeverity(tc.in); got != tc.want {
			t.Errorf("NormalizeSeverity(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := NormalizeSeverity("banana"); got != "" {
		t.Errorf("unknown must stay empty, got %q", got)
	}
}

func TestStatusErrorErrorString(t *testing.T) {
	e := &StatusError{Status: 400, Code: "bad_json", Message: "broken"}
	assert.Equal(t, "broken", e.Error())
}

func TestRegistryReplaceEntryAndEmptyProtocols(t *testing.T) {
	reg := NewRegistry()
	reg.Replace(map[string]string{"a": "src-a", "b": ""})
	reg.AddEntry("c", "src-c", "sec")
	reg.ReplaceEntries(map[string]Entry{
		"d": {Source: "src-d", BotSecret: "s2", Protocols: []string{"webhook", "grafana"}},
		"e": {Source: "src-e"}, // empty protocol set accepts nothing (fail-closed)
	})
	assert.Equal(t, 2, reg.Len())
	_, ok := reg.Source("a")
	assert.False(t, ok, "ReplaceEntries swaps the whole set")
	src, secret, ok := reg.Entry("d")
	require.True(t, ok)
	assert.Equal(t, "src-d", src)
	assert.Equal(t, "s2", secret)
	e, ok := reg.FullEntry("e")
	require.True(t, ok)
	assert.False(t, e.Accepts("webhook"), "empty set = no protocol")
	assert.False(t, e.Accepts("anything"))
	full, _ := reg.FullEntry("d")
	assert.True(t, full.Accepts("grafana"))
	assert.False(t, full.Accepts("dingtalk"))
}

func TestRegistryHotAddRemoveAndProtocols(t *testing.T) {
	reg := NewRegistry()
	reg.AddFullEntry("tok", Entry{Source: "mibee-nvr", Protocols: []string{"webhook"}})
	e, ok := reg.FullEntry("tok")
	require.True(t, ok)
	assert.Equal(t, "mibee-nvr", e.Source)
	assert.True(t, e.Accepts("webhook"))
	assert.False(t, e.Accepts("grafana"))
	reg.Remove("tok")
	_, ok = reg.FullEntry("tok")
	assert.False(t, ok)
	reg.Add("hot", "src")
	assert.Equal(t, 1, reg.Len())
	_, ok = reg.Source("hot")
	assert.True(t, ok)
	assert.True(t, strings.HasPrefix("hot", "h"))
}
