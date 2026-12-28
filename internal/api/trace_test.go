package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #125: GET /api/v1/notifications/{id}/trace assembles ingress, rule,
// gate outcome, deliveries, recipients, escalations, silences and trace id.
func TestNotificationTraceEndpoint(t *testing.T) {
	db, _, _ := newTestAPI(t)
	ctx := context.Background()
	ev := &bellapi.Event{ID: "ev-trace-1", Source: "mibee-nvr", SourceRef: "cam-2", Type: "cam.offline", Severity: bellapi.SeverityCritical, Title: "cam offline", Node: "node", FiredAt: time.Now(), CreatedAt: time.Now(), DedupKey: "k2"}
	require.NoError(t, db.InsertEvent(ctx, ev))
	rl := &rule.Rule{Name: "nvr", Match: rule.Match{Source: "mibee-nvr"}, Channels: []string{"ch"}, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, rl))
	n := &store.Notification{ID: "n-trace-1", EventID: ev.ID, RuleID: rl.ID, Severity: "critical", Title: "cam offline", Body: "b", Lang: "zh-CN", Source: "mibee-nvr", SourceRef: "cam-2", TraceID: "4bf92f3577b34da6a3ce929d0e0e4736"}
	require.NoError(t, db.InsertNotification(ctx, n))
	require.NoError(t, db.InsertDelivery(ctx, &store.Delivery{NotificationID: n.ID, ChannelName: "ch", Status: "sent", Attempt: 1}))
	require.NoError(t, db.InsertEscalation(ctx, &store.Escalation{NotificationID: n.ID, DedupKey: "k2", DueAt: time.Now().Add(time.Minute)}))
	_, err := db.ExecContext(ctx, `INSERT INTO notification_recipients (notification_id, subscription_id, dedup_key, outcome, created_at) VALUES (?,?,?,?,?)`, n.ID, 7, "k2", "queued", time.Now().UnixMilli())
	require.NoError(t, err)
	require.NoError(t, db.InsertSilence(ctx, &store.Silence{Match: rule.Match{}, StartsAt: time.Now(), EndsAt: time.Now().Add(time.Hour), Comment: "m", CreatedBy: "admin"}))

	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	am := auth.New(hash, "trace")
	am.Reset(hash)
	tok, err := am.IssueToken()
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: NewHub(8), Password: hash, Auth: am,
		Outcomes: func() []pipeline.Outcome {
			return []pipeline.Outcome{{EventID: ev.ID, Outcome: "notified", Gate: "silence", Rule: "nvr", NotificationID: n.ID}}
		}})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/"+n.ID+"/trace", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", out["trace_id"])
	assert.NotNil(t, out["event"])
	assert.NotNil(t, out["rule"])
	assert.NotNil(t, out["outcome"])
	assert.Len(t, out["deliveries"], 1)
	assert.Len(t, out["escalations"], 1)
	assert.Len(t, out["recipients"], 1)
	assert.Len(t, out["silences"].([]any), 1)

	// missing notification → 404; non-GET → 405
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notifications/ghost/trace", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+n.ID+"/trace", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// #125: mutating config (rules/channels/tokens/silences) publishes a config
// SSE event so topology refreshes in under a second; hub.Seq exposes the
// latest id for the "latest" live-only cursor (#120).
func TestConfigEventPublishedOnRuleCreate(t *testing.T) {
	db, _, _ := newTestAPI(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{Name: "c1", Type: "generic", Enabled: true, Mode: "broadcast"}))
	hub := NewHub(8)
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	am := auth.New(hash, "cfg")
	am.Reset(hash)
	tok, err := am.IssueToken()
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: hub, Password: hash, Auth: am})
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rules", strings.NewReader(`{"name":"r1","match":{},"channels":["c1"]}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	evs := hub.Replay(0)
	require.NotEmpty(t, evs)
	assert.Equal(t, "config", evs[len(evs)-1].Kind)
	assert.EqualValues(t, 1, hub.Seq())
}

// #120/#125: the SSE stream accepts last_event_id=latest (live-only, no
// replay ring) and a numeric cursor; replay of old ids is skipped.
func TestStreamLatestCursorSkipsReplay(t *testing.T) {
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	mgr := auth.New(hash, "sse-latest")
	mgr.Reset(hash)
	hub := NewHub(8)
	hub.Publish("notification", map[string]string{"id": "old"})
	require.EqualValues(t, 1, hub.Seq())
	h := New(Config{Hub: hub, Password: hash, Auth: mgr})
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	st, err := mgr.IssueStreamToken()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/stream?token="+st+"&last_event_id=latest", nil)
	require.NoError(t, err)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	// first bytes = ": connected" comment, then live event
	hub.Publish("notification", map[string]string{"id": "fresh"})
	bodyCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		bodyCh <- string(buf[:n])
	}()
	var body string
	deadline := time.After(2 * time.Second)
	for !strings.Contains(body, "fresh") {
		select {
		case b := <-bodyCh:
			body += b
			go func() {
				buf := make([]byte, 4096)
				n, _ := resp.Body.Read(buf)
				bodyCh <- string(buf[:n])
			}()
		case <-deadline:
			t.Fatalf("timed out waiting for fresh event, got %q", body)
		}
	}
	assert.NotContains(t, body, "old", "latest cursor must skip the replay ring")
	assert.Contains(t, body, "fresh")
}
