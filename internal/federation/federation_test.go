package federation

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenMatches(t *testing.T) {
	assert.True(t, TokenMatches("sekrit", "sekrit"))
	assert.False(t, TokenMatches("sekrit", "wrong"))
	assert.False(t, TokenMatches("", ""), "empty expected token never matches")
	assert.False(t, TokenMatches("", "x"))
}

// A push must reach every configured site with the right auth header and a
// decodable wire body; per-site outcomes land in Statuses.
func TestPusherDelivers(t *testing.T) {
	var mu sync.Mutex
	var got []Wire
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != AcceptPath {
			http.NotFound(w, r)
			return
		}
		auths = append(auths, r.Header.Get("Authorization"))
		var ws Wire
		require.NoError(t, json.NewDecoder(r.Body).Decode(&ws))
		mu.Lock()
		got = append(got, ws)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":7}`)
	}))
	t.Cleanup(srv.Close)

	p := NewPusher("center", []config.FederationSite{
		{Name: "home", URL: srv.URL, Token: "tok-home", AllowInsecure: true},
	}, slog.Default())

	p.PushSilence("upsert", WireSilence{
		Match: rule.Match{Source: "mibee-nvr"}, StartsAt: 1_700_000_000_000, EndsAt: 1_700_000_360_000, Comment: "net upgrade",
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	require.Len(t, got, 1)
	assert.Equal(t, "center", got[0].Origin)
	assert.Equal(t, "upsert", got[0].Op)
	assert.Equal(t, "mibee-nvr", got[0].Silence.Match.Source)
	assert.Equal(t, int64(1_700_000_000_000), got[0].Silence.StartsAt)
	mu.Unlock()
	assert.Equal(t, "Bearer tok-home", auths[0])

	st := p.Statuses()
	require.Len(t, st, 1)
	assert.True(t, st[0].LastOK)
	assert.True(t, st[0].HasPush)
	assert.Empty(t, st[0].Error)
}

// A rejecting or unreachable site records its failure without affecting the
// others — silence propagation is fan-out, not all-or-nothing.
func TestPusherRecordsFailure(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(ok.Close)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	badURL := bad.URL
	bad.Close() // unreachable

	p := NewPusher("center", []config.FederationSite{
		{Name: "good", URL: ok.URL, Token: "t", AllowInsecure: true},
		{Name: "refused", URL: badURL, Token: "t", AllowInsecure: true},
	}, slog.Default())
	p.PushSilence("delete", WireSilence{ID: 3})

	deadline := time.Now().Add(2 * time.Second)
	for {
		st := p.Statuses()
		if (st[0].HasPush && st[1].HasPush) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	byName := map[string]SiteStatus{}
	for _, s := range p.Statuses() {
		byName[s.Name] = s
	}
	assert.True(t, byName["good"].LastOK)
	assert.False(t, byName["refused"].LastOK)
	assert.NotEmpty(t, byName["refused"].Error)
}
