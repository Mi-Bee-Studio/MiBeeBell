package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeL2 spins up an OpenAI-compatible /chat/completions answering with a
// canned content string.
func fakeL2(t *testing.T, content string) *OpenAICompat {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		payload, _ := json.Marshal(content)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(payload) + `}}]}`))
	}))
	t.Cleanup(srv.Close)
	return NewOpenAICompat(ProviderConfig{Name: "fake", BaseURL: srv.URL, Model: "m", Timeout: 2 * time.Second})
}

func TestNLQueryFilterParsesFencedJSON(t *testing.T) {
	p := fakeL2(t, "```json\n{\"since_hours\":24,\"severity\":\"critical\",\"source\":\"mibee-nvr\"}\n```")
	f, err := NLQueryFilter(context.Background(), []*OpenAICompat{p}, "昨天 NVR 的严重告警", time.Now(), []string{"mibee-nvr", "mibee-steward"}, nil, "")
	require.NoError(t, err)
	assert.Equal(t, 24, f.SinceHours)
	assert.Equal(t, "critical", f.Severity)
	assert.Equal(t, "mibee-nvr", f.Source)
}

func TestNLQueryFilterSanitizes(t *testing.T) {
	p := fakeL2(t, `{"since_hours":99999,"severity":"SUPER_BAD","keyword":"`+strings.Repeat("x", 200)+`","unread":true}`)
	f, err := NLQueryFilter(context.Background(), []*OpenAICompat{p}, "junk", time.Now(), nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, 720, f.SinceHours, "window clamps to 30d")
	assert.Empty(t, f.Severity, "unknown severity drops")
	assert.Len(t, f.Keyword, 80)
	assert.True(t, f.Unread)
}

func TestNLQueryFilterNoProvider(t *testing.T) {
	_, err := NLQueryFilter(context.Background(), nil, "anything", time.Now(), nil, nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no tier-2")
}

func TestNLQueryFilterFailsOverToSecondProvider(t *testing.T) {
	bad := NewOpenAICompat(ProviderConfig{Name: "bad", BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: 300 * time.Millisecond})
	good := fakeL2(t, `{"severity":"warning"}`)
	f, err := NLQueryFilter(context.Background(), []*OpenAICompat{bad, good}, "q", time.Now(), nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, "warning", f.Severity)
}

func TestNLQueryFilterGarbageOutput(t *testing.T) {
	p := fakeL2(t, "I cannot answer that in JSON")
	_, err := NLQueryFilter(context.Background(), []*OpenAICompat{p}, "q", time.Now(), nil, nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no JSON object")
}
