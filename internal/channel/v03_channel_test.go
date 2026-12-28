package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #115: platform error envelopes are classified — permanent rejections are
// marked as http 400 (never retried by dispatch), transient rate-limit/busy
// codes as http 503 (retryable).
func TestPlatformErrorClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if strings.Contains(r.URL.RawQuery, "key=rate") {
			_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"api freq out of limit"}`))
			return
		}
		_, _ = w.Write([]byte(`{"errcode":93000,"errmsg":"invalid webhook url"}`))
	}))
	defer srv.Close()

	ch, err := Build("wecom_robot", map[string]string{"key": "bad", "api_base": srv.URL})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400", "permanent platform error classifies as 4xx")
	assert.Contains(t, err.Error(), "93000")

	ch2, err := Build("wecom_robot", map[string]string{"key": "rate", "api_base": srv.URL})
	require.NoError(t, err)
	err = ch2.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 503", "rate-limit platform error stays retryable")
}

// #115: Telegram parse_mode=HTML must receive escaped user content.
func TestTelegramEscapesHTML(t *testing.T) {
	var payload map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	ch, err := Build("telegram", map[string]string{"token": "BOT", "chat_id": "42", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "<b>cam & 1</b>", Body: "a < b & c > d", Severity: bellapi.SeverityError,
	}))
	assert.Equal(t, "&lt;b&gt;cam &amp; 1&lt;/b&gt;\na &lt; b &amp; c &gt; d", payload["text"])
	assert.Equal(t, "HTML", payload["parse_mode"])
}
