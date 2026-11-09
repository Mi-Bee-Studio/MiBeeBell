package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnsPath(t *testing.T) {
	assert.True(t, OwnsPath("/"))
	assert.True(t, OwnsPath("/history"))
	assert.True(t, OwnsPath("/rules"))
	assert.True(t, OwnsPath("/channels"))
	assert.True(t, OwnsPath("/login"))
	assert.True(t, OwnsPath("/assets/app.js"))
	assert.True(t, OwnsPath("/favicon.svg"))
	assert.False(t, OwnsPath("/mykey/标题/内容"), "bark paths are not UI")
	assert.False(t, OwnsPath("/naskey"))
	// every SPA page must own its path or bark_compat=true steals it
	// (/settings and /subscriptions were exactly that gap)
	assert.True(t, OwnsPath("/settings"))
	assert.True(t, OwnsPath("/subscriptions"))
	// PWA install assets (manifest + service worker) are UI too
	assert.True(t, OwnsPath("/manifest.webmanifest"))
	assert.True(t, OwnsPath("/sw.js"))
}

func TestHandlerServesIndexAndFallback(t *testing.T) {
	h := Handler()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/html")

	// SPA deep link falls back to index
	resp2, err := http.Get(srv.URL + "/history")
	require.NoError(t, err)
	defer func() { _ = resp2.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp2.StatusCode)
}
