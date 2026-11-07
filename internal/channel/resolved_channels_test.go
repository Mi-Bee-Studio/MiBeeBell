package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recovery is a resolved message for a critical alert — the worst case for
// channels that map severity to urgency.
func recovery() bellapi.RenderedMessage {
	m := msg()
	m.Title = "✅【已恢复】cam-1 恢复"
	m.Severity = bellapi.SeverityCritical
	m.DedupKey = "mibee-nvr/health.lost/cam-1"
	m.Resolved = true
	return m
}

// recorder captures every request a fake platform receives.
type recorder struct {
	mu   sync.Mutex
	reqs []recorded
}

type recorded struct {
	path, rawQuery, auth string
	body                 []byte
}

func (r *recorder) server(t *testing.T, status int, reply string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, recorded{path: req.URL.EscapedPath(), rawQuery: req.URL.RawQuery,
			auth: req.Header.Get("Authorization"), body: b})
		r.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (r *recorder) json(t *testing.T, i int) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(t, len(r.reqs), i)
	var m map[string]any
	require.NoError(t, json.Unmarshal(r.reqs[i].body, &m))
	return m
}

// PagerDuty pairs by dedup_key: a recovery resolves the incident instead
// of triggering a new one (before the fix every recovery re-triggered).
func TestPagerDutyResolvesRecovery(t *testing.T) {
	rec := &recorder{}
	srv := rec.server(t, http.StatusAccepted, `{"status":"success"}`)
	ch, err := Build("pagerduty", map[string]string{"routing_key": "RK1", "api_base": srv.URL})
	require.NoError(t, err)

	require.NoError(t, ch.Send(context.Background(), recovery()))
	got := rec.json(t, 0)
	assert.Equal(t, "resolve", got["event_action"])
	assert.Equal(t, "mibee-nvr/health.lost/cam-1", got["dedup_key"])
	assert.Equal(t, "RK1", got["routing_key"])

	// a recovery that cannot be paired has nothing to resolve: no request
	unpaired := recovery()
	unpaired.DedupKey = ""
	require.NoError(t, ch.Send(context.Background(), unpaired))
	rec.mu.Lock()
	assert.Len(t, rec.reqs, 1, "no incident opened for an unpairable recovery")
	rec.mu.Unlock()
}

// Opsgenie identifies an alert by alias: faults carry the dedup key as the
// alias (repeats de-duplicate on the open alert) and recoveries close it.
func TestOpsgenieAliasAndClose(t *testing.T) {
	rec := &recorder{}
	srv := rec.server(t, http.StatusAccepted, `{"result":"Request will be processed"}`)
	ch, err := Build("opsgenie", map[string]string{"api_key": "GK1", "api_base": srv.URL})
	require.NoError(t, err)

	fault := msg()
	fault.DedupKey = "mibee-nvr/health.lost/cam-1"
	require.NoError(t, ch.Send(context.Background(), fault))
	created := rec.json(t, 0)
	assert.Equal(t, "mibee-nvr/health.lost/cam-1", created["alias"])
	rec.mu.Lock()
	assert.Equal(t, "/v2/alerts", rec.reqs[0].path)
	rec.mu.Unlock()

	require.NoError(t, ch.Send(context.Background(), recovery()))
	rec.mu.Lock()
	closeReq := rec.reqs[1]
	rec.mu.Unlock()
	assert.Equal(t, "/v2/alerts/"+url.PathEscape("mibee-nvr/health.lost/cam-1")+"/close", closeReq.path)
	assert.Equal(t, "identifierType=alias", closeReq.rawQuery)
	assert.Equal(t, "GenieKey GK1", closeReq.auth)
	closed := rec.json(t, 1)
	assert.Equal(t, "MiBeeBell", closed["source"])

	unpaired := recovery()
	unpaired.DedupKey = ""
	require.NoError(t, ch.Send(context.Background(), unpaired))
	rec.mu.Lock()
	assert.Len(t, rec.reqs, 2, "an unpairable recovery opens nothing")
	rec.mu.Unlock()
}

// A recovery is delivered at normal urgency: never ntfy urgent, never a
// Pushover emergency (retry until acknowledged), never a Bark
// time-sensitive push through focus mode — whatever the alert's severity.
func TestRecoveryNeverUrgent(t *testing.T) {
	ctx := context.Background()

	ntfyRec := &recorder{}
	ntfy, err := Build("ntfy", map[string]string{"topic": "t", "server": ntfyRec.server(t, 200, `{}`).URL})
	require.NoError(t, err)
	require.NoError(t, ntfy.Send(ctx, recovery()))
	np := ntfyRec.json(t, 0)
	assert.EqualValues(t, 3, np["priority"], "ntfy default priority")
	assert.Equal(t, []any{"white_check_mark"}, np["tags"])

	poRec := &recorder{}
	po, err := Build("pushover", map[string]string{"token": "tk", "user": "u", "api_base": poRec.server(t, 200, `{"status":1}`).URL})
	require.NoError(t, err)
	require.NoError(t, po.Send(ctx, recovery()))
	poRec.mu.Lock()
	form, err := url.ParseQuery(string(poRec.reqs[0].body))
	poRec.mu.Unlock()
	require.NoError(t, err)
	assert.Equal(t, "0", form.Get("priority"), "normal priority")
	assert.Empty(t, form.Get("retry"), "no emergency retry for a recovery")

	barkRec := &recorder{}
	bark, err := Build("bark", map[string]string{"key": "k", "server": barkRec.server(t, 200, `{"code":200}`).URL})
	require.NoError(t, err)
	require.NoError(t, bark.Send(ctx, recovery()))
	bp := barkRec.json(t, 0)
	assert.Nil(t, bp["level"], "no time-sensitive push for a recovery")
}

// The generic webhook body carries the recovery flag and the pairing key
// (before the fix dedup_key was always "" — the dispatcher never set it).
func TestWebhookCarriesResolved(t *testing.T) {
	rec := &recorder{}
	ch, err := Build("webhook", map[string]string{"url": rec.server(t, 200, `{}`).URL})
	require.NoError(t, err)

	require.NoError(t, ch.Send(context.Background(), recovery()))
	got := rec.json(t, 0)
	assert.Equal(t, true, got["resolved"])
	assert.Equal(t, "mibee-nvr/health.lost/cam-1", got["dedup_key"])

	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, false, rec.json(t, 1)["resolved"], "a fault says so explicitly")
}
