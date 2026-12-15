// Package plugintest is the conformance kit every extension channel must
// pass before it ships (docs/plugin-dev.md §testing). It drives the plugin
// through its real build path against an httptest target and asserts the
// contract: sane rate-limit declaration, success delivery, error paths that
// stay errors (retry decisions belong to the dispatcher), and credentials
// that never leak into returned error strings.
package plugintest

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ChannelFixture describes the extension channel under test.
type ChannelFixture struct {
	// Name is the registered channel type identifier.
	Name string
	// Config is the plugin's build config. The kit overwrites APIBaseKey
	// with the httptest server URL, so the plugin must reach its remote API
	// through that one override.
	Config map[string]string
	// APIBaseKey is the config key carrying the API base URL ("" = plugin
	// has no base override — then only the sanity bars run).
	APIBaseKey string
	// Credentials are the secret values that must never appear in error
	// strings (access keys, tokens, passwords…).
	Credentials []string
	// Handler mocks the plugin's remote API. Called for every Send; swap
	// `Kit.Handler` mid-run to simulate API failures.
	Handler http.HandlerFunc
	// Message is the rendered message delivered by the conformance run.
	Message bellapi.RenderedMessage
}

// RunChannelConformance runs the full bar and returns the built channel so
// the plugin's own tests can continue with it (extra assertions).
func RunChannelConformance(t *testing.T, fx ChannelFixture) bellapi.Channel {
	t.Helper()
	kit := fx // mutable copy: tests swap Kit.Handler to simulate failures
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kit.Handler != nil {
			kit.Handler(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfg := make(map[string]string, len(fx.Config))
	for k, v := range fx.Config {
		cfg[k] = v
	}
	if fx.APIBaseKey != "" {
		cfg[fx.APIBaseKey] = srv.URL
	}

	ch, err := channel.Build(fx.Name, cfg)
	require.NoError(t, err, "build from config")
	require.NotNil(t, ch, "build returns a usable channel")

	burst, window := ch.RateLimit()
	require.Greater(t, burst, 0, "rate-limit burst must be positive")
	require.Greater(t, window, time.Duration(0), "rate-limit window must be positive")

	t.Run("success delivery", func(t *testing.T) {
		kit.Handler = fx.Handler
		require.NoError(t, ch.Send(t.Context(), fx.Message), "delivery against a healthy API")
	})

	t.Run("server error stays an error", func(t *testing.T) {
		kit.Handler = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}
		err := ch.Send(t.Context(), fx.Message)
		require.Error(t, err, "a 5xx must surface as an error (dispatcher owns retry)")
		assertNoCredentialLeak(t, fx, err)
	})

	t.Run("client error stays an error", func(t *testing.T) {
		kit.Handler = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}
		err := ch.Send(t.Context(), fx.Message)
		require.Error(t, err, "a 4xx must surface as an error (config problem, no silent drop)")
		assertNoCredentialLeak(t, fx, err)
	})

	return ch
}

// assertNoCredentialLeak verifies credentials never appear in error strings
// (audit logs and delivery records are read by everyone with UI access).
func assertNoCredentialLeak(t *testing.T, fx ChannelFixture, err error) {
	t.Helper()
	for _, cred := range fx.Credentials {
		if cred == "" {
			continue
		}
		require.NotContains(t, err.Error(), cred,
			"credentials must never appear in error strings")
	}
}
