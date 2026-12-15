//go:build linux || windows

package desktop

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RunTray's argument validation (systray platforms only — the stub returns
// ErrTrayUnsupported before validating). The systray event loop itself is
// never started in tests: it would grab a real tray icon / need DBus.
func TestRunTrayValidation(t *testing.T) {
	_, err := RunTray(TrayConfig{Icon: iconPNG})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OnQuit")

	_, err = RunTray(TrayConfig{OnQuit: func() {}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "icon")
}

func TestTrayTooltip(t *testing.T) {
	base := "MiBeeBell 0.2.2 — http://127.0.0.1:9080"
	assert.Equal(t, base+" · running", TrayTooltip(base, true))
	assert.Equal(t, base+" · unreachable", TrayTooltip(base, false))
}

func TestProbeHealth(t *testing.T) {
	client := &http.Client{Timeout: 2 * time.Second}

	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ok.Close()
	assert.True(t, probeHealth(client, ok.URL))

	// any path other than /healthz (even on a live server) counts as unhealthy
	assert.False(t, probeHealth(client, ok.URL+"/nowhere")) // probes /nowhere/healthz → 404

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	assert.False(t, probeHealth(client, srv.URL))

	// connection refused → false, no panic
	assert.False(t, probeHealth(client, "http://127.0.0.1:1"))
}
