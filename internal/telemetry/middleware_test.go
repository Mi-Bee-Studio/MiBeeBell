package telemetry

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// SSE regression (2026-11-02): statusRecorder must preserve http.Flusher —
// /api/stream does w.(http.Flusher) and failed with "streaming unsupported"
// once every request went through this middleware (both TCP and gateway
// listeners), silently breaking the live event bus in the embedded UI.
func TestHTTPMiddlewarePreservesFlusher(t *testing.T) {
	sawFlusher := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		require.True(t, ok, "middleware must forward http.Flusher to the handler")
		f.Flush()
		sawFlusher = true
	})
	rec := httptest.NewRecorder()
	HTTPMiddleware("tcp", inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/stream", nil))
	require.True(t, sawFlusher)
	require.True(t, rec.Flushed, "flush must reach the underlying recorder")
}
