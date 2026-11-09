package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fwdServer captures federation envelopes the bell-forward channel POSTs.
type fwdServer struct {
	*httptest.Server
	mu   sync.Mutex
	body map[string]any
	hits int
	code int
}

func newFwdServer(t *testing.T, code int) *fwdServer {
	t.Helper()
	s := &fwdServer{code: code}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		s.mu.Lock()
		s.body = env
		s.hits++
		s.mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *fwdServer) envelope() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body
}

func (s *fwdServer) hitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

func fwdMsg(sev string) bellapi.RenderedMessage {
	return bellapi.RenderedMessage{
		Title: "cam-1 离线", Body: "NVR-01 失联", Severity: sev, Lang: "zh-CN",
		EventID: "e-1", DedupKey: "mibee-nvr/health.lost/cam-1",
		Source: "mibee-nvr", SourceRef: "cam-1", Type: "health.lost",
		Tags: map[string]string{"zone": "lab"},
	}
}

func TestBellForwardEnvelope(t *testing.T) {
	srv := newFwdServer(t, http.StatusOK)
	ch, err := Build("bell-forward", map[string]string{
		"url": srv.URL + "/api/ingest/webhook/tok", "site": "home",
	})
	require.NoError(t, err)

	require.NoError(t, ch.Send(context.Background(), fwdMsg("error")))
	env := srv.envelope()
	require.NotNil(t, env)
	assert.Equal(t, float64(1), env["version"])
	assert.Equal(t, "mibee-bell", env["origin"])
	assert.Equal(t, "home", env["site"])
	assert.NotEmpty(t, env["forwarded_at"])
	// flat webhook-ingest shape: the aggregator parses these zero-change
	assert.Equal(t, "health.lost", env["type"])
	assert.Equal(t, "error", env["severity"])
	assert.Equal(t, "cam-1 离线", env["title"])
	assert.Equal(t, "NVR-01 失联", env["body"])
	assert.Equal(t, "cam-1", env["source_ref"])
	assert.Equal(t, "home/mibee-nvr/health.lost/cam-1", env["dedup_key"], "site-prefixed: cross-site keys never collide")
	assert.Equal(t, map[string]any{"zone": "lab"}, env["tags"])
	assert.Equal(t, false, env["resolved"])
	assert.Equal(t, "zh-CN", env["lang"])
	assert.Equal(t, "bell-forward", ch.Name())

	// recoveries forward as resolved (the aggregator's incident channels
	// close on them) with the fault's severity, per the render contract
	m := fwdMsg("info")
	m.Resolved = true
	require.NoError(t, ch.Send(context.Background(), m))
	assert.Equal(t, true, srv.envelope()["resolved"])
}

func TestBellForwardSelector(t *testing.T) {
	srv := newFwdServer(t, http.StatusOK)
	ch, err := Build("bell-forward", map[string]string{
		"url": srv.URL, "site": "home", "severity_gte": "error", "source": "mibee-nvr",
	})
	require.NoError(t, err)

	require.NoError(t, ch.Send(context.Background(), fwdMsg("info")), "below the floor is not an error")
	assert.Zero(t, srv.hitCount(), "info is not forwarded")
	require.NoError(t, ch.Send(context.Background(), fwdMsg("error")))
	assert.Equal(t, 1, srv.hitCount())

	other := fwdMsg("error")
	other.Source = "steward"
	require.NoError(t, ch.Send(context.Background(), other))
	assert.Equal(t, 1, srv.hitCount(), "a non-matching source is not forwarded")

	// full selector incl. expression and tags (owner ruling: full selector)
	chExpr, err := Build("bell-forward", map[string]string{
		"url": srv.URL, "site": "home", "expr": "severity >= error and zone = lab",
	})
	require.NoError(t, err)
	require.NoError(t, chExpr.Send(context.Background(), fwdMsg("error")))
	assert.Equal(t, 2, srv.hitCount())
	noTag := fwdMsg("error")
	noTag.Tags = nil
	require.NoError(t, chExpr.Send(context.Background(), noTag))
	assert.Equal(t, 2, srv.hitCount(), "expression filters fail closed")
}

// Anti-loop: an event that originated at ANOTHER Bell (source bell-*) is
// never forwarded — a hub's re-routing must not echo forwards around the
// ring. Skipped silently: not forwarding a loop is the correct outcome.
func TestBellForwardAntiLoop(t *testing.T) {
	srv := newFwdServer(t, http.StatusOK)
	ch, err := Build("bell-forward", map[string]string{"url": srv.URL, "site": "home"})
	require.NoError(t, err)
	loop := fwdMsg("error")
	loop.Source = "bell-office"
	require.NoError(t, ch.Send(context.Background(), loop))
	assert.Zero(t, srv.hitCount())
}

func TestBellForwardConfig(t *testing.T) {
	_, err := Build("bell-forward", map[string]string{})
	require.ErrorContains(t, err, "url")
	_, err = Build("bell-forward", map[string]string{"url": "http://x", "expr": "zone ="})
	require.ErrorContains(t, err, "expression", "a broken selector fails at build time, never at send time")
	_, err = Build("bell-forward", map[string]string{"url": "http://x", "severity_gte": "loud"})
	require.ErrorContains(t, err, "severity_gte")

	srv := newFwdServer(t, http.StatusInternalServerError)
	ch, err := Build("bell-forward", map[string]string{"url": srv.URL, "site": "home"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), fwdMsg("error"))
	require.Error(t, err, "non-2xx answers surface as an error so dispatch retries")
	burst, window := ch.RateLimit()
	assert.Equal(t, 30, burst)
	assert.Equal(t, "1m0s", window.String())
}
