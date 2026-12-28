package botcompat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubEntries struct{ known map[string]webhook.Entry }

func (s stubEntries) Entry(token string) (source, botSecret string, ok bool) {
	e, found := s.known[token]
	return e.Source, e.BotSecret, found
}

type nopBus struct{}

func (nopBus) Publish(*bellapi.Event) {}

func newTestMount() Mount {
	return Mount{Entries: stubEntries{known: map[string]webhook.Entry{
		"tok": {Source: "src", BotSecret: "sec"},
	}}, Bus: nopBus{}, Node: "n", Limit: NewLimiter(), Now: time.Now}
}

func TestPayloadErrorMessage(t *testing.T) {
	err := &PayloadError{Code: 9498, Message: "invalid sign"}
	assert.Equal(t, "invalid sign", err.Error())
}

func TestMountTokenValidation(t *testing.T) {
	m := newTestMount()
	w := httptest.NewRecorder()
	_, ok := m.Token(w, httptest.NewRequest(http.MethodPost, "/api/ingest/feishu-bot/", nil), "feishu-bot")
	require.False(t, ok, "empty token rejected")
	assert.Equal(t, http.StatusNotFound, w.Code)

	for _, bad := range []string{"a/b", "a%23", "a%3F"} {
		w = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/feishu-bot/"+bad, nil)
		_, ok = m.Token(w, req, "feishu-bot")
		assert.False(t, ok, "URL-hostile token %q rejected", bad)
	}

	w = httptest.NewRecorder()
	token, ok := m.Token(w, httptest.NewRequest(http.MethodPost, "/api/ingest/feishu-bot/tok", nil), "feishu-bot")
	require.True(t, ok)
	assert.Equal(t, "tok", token)
}

func TestMountGatePaths(t *testing.T) {
	m := newTestMount()

	// wrong method
	w := httptest.NewRecorder()
	_, ok := m.Gate(w, httptest.NewRequest(http.MethodGet, "/api/ingest/feishu-bot/tok", nil), "feishu-bot")
	require.False(t, ok)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// unknown token
	w = httptest.NewRecorder()
	_, ok = m.Gate(w, httptest.NewRequest(http.MethodPost, "/api/ingest/wecom-bot/nope", nil), "wecom-bot")
	require.False(t, ok)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// rate limit: burst 120 exhausted → 429
	last := time.Now()
	m.Now = func() time.Time { return last }
	var allowed int
	for i := 0; i < 125; i++ {
		w = httptest.NewRecorder()
		_, ok = m.Gate(w, httptest.NewRequest(http.MethodPost, "/api/ingest/feishu-bot/tok", nil), "feishu-bot")
		if ok {
			allowed++
		} else if w.Code == http.StatusTooManyRequests {
			break
		}
	}
	assert.Equal(t, 120, allowed, "burst 120 allowed before 429")
}

func TestSplitTitleBody(t *testing.T) {
	title, body := SplitTitleBody("第一行\n第二行\n第三行")
	assert.Equal(t, "第一行", title)
	assert.Equal(t, "第二行\n第三行", body)

	title, body = SplitTitleBody("只有一行")
	assert.Equal(t, "只有一行", title)
	assert.Equal(t, "只有一行", body, "single line keeps whole text in both")

	title, body = SplitTitleBody("\n\n跳过空行取首个非空\n其余")
	assert.Equal(t, "跳过空行取首个非空", title)
	assert.Equal(t, "其余", body)

	long := strings.Repeat("长", 130)
	title, _ = SplitTitleBody(long)
	assert.Len(t, []rune(title), 121, "120 runes + ellipsis")
	assert.True(t, strings.HasSuffix(title, "…"))
}

func TestNewEventDefaults(t *testing.T) {
	m := newTestMount()
	ev := m.NewEvent("src", "compat.message", "t", "b", nil, "{}")
	assert.Equal(t, bellapi.SeverityWarning, ev.Severity, "robot payloads carry no severity signal")
	assert.NotNil(t, ev.Tags, "nil tags map materialized")
	assert.Equal(t, "n", ev.Node)
	assert.False(t, ev.FiredAt.IsZero(), "FiredAt stamped from mount clock")
}
