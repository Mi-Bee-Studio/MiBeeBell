package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func TestNewHTTPClientDefaultsAndProxy(t *testing.T) {
	c, err := newHTTPClient("")
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.Equal(t, 10*time.Second, c.Timeout)

	// bad proxy URL errors
	_, err = newHTTPClient("://bad")
	require.Error(t, err)

	// a proxy actually routes requests through it
	var viaProxy bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		viaProxy = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxy.Close)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	pc, err := newHTTPClient(proxy.URL)
	require.NoError(t, err)
	resp, err := pc.Get(target.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.True(t, viaProxy, "traffic went through the proxy")
}

func TestSMTPVariants(t *testing.T) {
	// default port when omitted
	ch, err := Build("smtp", map[string]string{"host": "h", "from": "f", "to": "a@x"})
	require.NoError(t, err)
	sc := ch.(*smtpChannel)
	assert.Equal(t, "25", sc.pool.accounts[0].Port)

	// plain body when no renderer wired (reset after test)
	prev := bodyRenderer
	bodyRenderer = nil
	t.Cleanup(func() { bodyRenderer = prev })

	var mail string
	sc.pool.send = func(_, _, _ string, _ string, _ []string, m []byte) error {
		mail = string(m)
		return nil
	}
	require.NoError(t, sc.Send(context.Background(), msg()))
	assert.Contains(t, mail, "text/html") // header always set
	assert.NotContains(t, mail, "<html>", "no renderer → plain body")

	// renderer wired → HTML body
	bodyRenderer = func(bellapi.RenderedMessage) string { return "<html>x</html>" }
	require.NoError(t, sc.Send(context.Background(), msg()))
	assert.Contains(t, mail, "<html>x</html>")
}

func TestTelegramMissingChatID(t *testing.T) {
	// `chat_id` is recipient-optional since the #72 follow-up: builds
	// empty, Send fails explicitly (audit-visible) instead of the build.
	ch, err := Build("telegram", map[string]string{"token": "T"})
	require.NoError(t, err)
	require.ErrorContains(t, ch.Send(context.Background(), msg()), `recipient "chat_id"`)
}

func TestWebhookBadURLRejected(t *testing.T) {
	_, err := Build("webhook", map[string]string{"url": "http://[::1]:namedport"})
	require.Error(t, err)
}

func TestScoutNamedPlaceholder(t *testing.T) {
	ch, err := Build("scout", map[string]string{"name": "scout-main"})
	require.NoError(t, err)
	assert.Equal(t, "scout", ch.Name())
}
