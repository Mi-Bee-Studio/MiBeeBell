package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
)

// TestSSEReplayEventsWritten exercises the writeSSE replay path: hub events
// published before connect must stream out to a valid stream token holder.
func TestSSEReplayEventsWritten(t *testing.T) {
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	hub := NewHub(8)
	hub.Publish("notification", map[string]string{"id": "n-replay"})

	mgr := auth.New(hash, "sse-test")
	h := New(Config{Hub: hub, Password: hash, Auth: mgr})
	mux := http.NewServeMux()
	h.Register(mux)

	st, err := mgr.IssueStreamToken()
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/stream?token="+st, nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "event: notification")
	assert.Contains(t, body, "n-replay")
	assert.Contains(t, body, "id: 1", "SSE id field from the ring sequence")
}

// A stream with nothing to replay must still put bytes on the wire at
// once: a buffering reverse proxy (the NAS desktop gateway) holds the
// response headers until the first body byte, and the browser's
// EventSource only opens on headers — before the fix the first byte was
// the 15s heartbeat, so the UI sat on "connecting" for 15s (measured
// through the gateway: headers at 15.008s, first chunk ": ping").
func TestSSEFirstByteIsImmediate(t *testing.T) {
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	mgr := auth.New(hash, "sse-test")
	h := New(Config{Hub: NewHub(8), Password: hash, Auth: mgr}) // empty ring: no replay
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	st, err := mgr.IssueStreamToken()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/stream?token="+st, nil)
	require.NoError(t, err)
	start := time.Now()
	resp, err := srv.Client().Do(req)
	require.NoError(t, err, "headers must arrive well before the heartbeat")
	defer func() { _ = resp.Body.Close() }()
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), time.Second, "first byte without waiting for an event or heartbeat")
	assert.True(t, strings.HasPrefix(string(buf[:n]), ":") || strings.HasPrefix(string(buf[:n]), "retry:"),
		"an SSE comment/retry line, invisible to EventSource handlers: %q", buf[:n])
}
