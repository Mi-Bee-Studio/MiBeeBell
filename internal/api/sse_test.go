package api

import (
	"context"
	"net/http"
	"net/http/httptest"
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
