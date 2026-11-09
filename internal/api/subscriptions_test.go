package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// newSubAPI is newTestAPI with the reload hook counted (subscription edits
// must hot-reload the dispatcher and the subscription service).
func newSubAPI(t *testing.T) (*store.DB, http.Handler, string, *atomic.Int64) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "subs.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	reloads := &atomic.Int64{}
	h := New(Config{DB: db, Hub: NewHub(8), Password: hash, Auth: auth.New(hash, "test"),
		OnReload: func() { reloads.Add(1) }})
	mux := http.NewServeMux()
	h.Register(mux)
	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/auth/login", "", `{"password":"pw123"}`)
	require.Equal(t, http.StatusOK, w.Code)
	return db, mux, out["token"].(string), reloads
}

// ntfyServer captures the topics an ntfy channel posts to; status lets a
// test make the server fail.
type ntfyServer struct {
	*httptest.Server
	mu     sync.Mutex
	topics []string
	status atomic.Int64
}

func newNtfyServer(t *testing.T) *ntfyServer {
	t.Helper()
	s := &ntfyServer{}
	s.status.Store(http.StatusOK)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p struct {
			Topic string `json:"topic"`
		}
		_ = json.Unmarshal(b, &p)
		s.mu.Lock()
		s.topics = append(s.topics, p.Topic)
		s.mu.Unlock()
		w.WriteHeader(int(s.status.Load()))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *ntfyServer) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.topics...)
}

func seedNtfy(t *testing.T, db *store.DB, srv *ntfyServer) {
	t.Helper()
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "ntfy-ops", Type: "ntfy", ConfigJSON: `{"server":"` + srv.URL + `","topic":"ops"}`, Enabled: true}))
}

const subBody = `{"Name":"张三 夜班","Match":{"source":"mibee-nvr","severity_gte":"warning"},
	"Channel":"ntfy-ops","Overrides":{"topic":" zhang-night "},"QuietHours":"23:00-07:00",
	"CriticalBypass":true,"QuietDigest":true,"NotifyResolved":true,"Enabled":true}`

func TestSubscriptionsCRUDFlow(t *testing.T) {
	db, mux, tok, reloads := newSubAPI(t)
	srv := newNtfyServer(t)
	seedNtfy(t, db, srv)

	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, subBody)
	require.Equal(t, http.StatusCreated, w.Code, out)
	id := int64(out["ID"].(float64))
	assert.Equal(t, "张三 夜班", out["Name"])
	assert.Equal(t, map[string]any{"topic": "zhang-night"}, out["Overrides"], "overrides trimmed; a topic is not a credential")
	assert.Equal(t, int64(1), reloads.Load(), "create hot-reloads")

	w, out = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions", tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	list := out["subscriptions"].([]any)
	require.Len(t, list, 1)
	keys := out["recipient_keys"].(map[string]any)
	assert.Equal(t, []any{"topic"}, keys["ntfy"], "the UI learns which fields a subscriber may override")
	assert.NotNil(t, out["stats"])

	path := "/api/v1/subscriptions/" + itoa(id)
	w, out = doJSON(t, mux, http.MethodGet, path, tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "23:00-07:00", out["QuietHours"])

	w, out = doJSON(t, mux, http.MethodPost, path+"/test", tok, "")
	require.Equal(t, http.StatusOK, w.Code, out)
	assert.Equal(t, []string{"zhang-night"}, srv.got(), "the test reaches the subscriber's own topic")

	upd := strings.Replace(strings.Replace(subBody, "张三 夜班", "张三", 1), `"QuietHours":"23:00-07:00"`, `"QuietHours":""`, 1)
	w, out = doJSON(t, mux, http.MethodPut, path, tok, upd)
	require.Equal(t, http.StatusOK, w.Code, out)
	got, err := db.GetSubscription(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "张三", got.Name)
	assert.Empty(t, got.QuietHours)
	assert.Equal(t, int64(2), reloads.Load())

	w, _ = doJSON(t, mux, http.MethodDelete, path, tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int64(3), reloads.Load())
	w, _ = doJSON(t, mux, http.MethodGet, path, tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodDelete, path, tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodPost, path+"/test", tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestSubscriptionValidation(t *testing.T) {
	db, mux, tok, reloads := newSubAPI(t)
	srv := newNtfyServer(t)
	seedNtfy(t, db, srv)
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, subBody)
	require.Equal(t, http.StatusCreated, w.Code)

	cases := []struct {
		name, from, to string
		status         int
		code           string
	}{
		{"name required", `"Name":"张三 夜班"`, `"Name":"  "`, 400, "missing"},
		{"channel must exist", `"Channel":"ntfy-ops"`, `"Channel":"ghost"`, 400, "unknown_channel"},
		{"only recipient fields override", `"Overrides":{"topic":" zhang-night "}`, `"Overrides":{"server":"https://evil.example"}`, 400, "bad_overrides"},
		{"quiet hours parse", `"QuietHours":"23:00-07:00"`, `"QuietHours":"25:00-07:00"`, 400, "bad_quiet_hours"},
		{"expression compiles", `"severity_gte":"warning"`, `"expr":"zone ="`, 400, "bad_expr"},
		{"severity is known", `"severity_gte":"warning"`, `"severity_gte":"loud"`, 400, "bad_match"},
		{"name length", `"Name":"张三 夜班"`, `"Name":"` + strings.Repeat("长", subscriptionNameMax+1) + `"`, 400, "name_too_long"},
		{"names are unique", `"Name":"张三 夜班"`, `"Name":"张三 夜班"`, 409, "name_taken"},
	}
	for _, c := range cases {
		w, out := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, strings.Replace(subBody, c.from, c.to, 1))
		assert.Equal(t, c.status, w.Code, c.name)
		if e, ok := out["error"].(map[string]any); ok {
			assert.Equal(t, c.code, e["code"], c.name)
		}
	}
	assert.Equal(t, int64(1), reloads.Load(), "rejected writes never reload")

	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/subscriptions/999", tok, strings.Replace(subBody, "张三 夜班", "新名字", 1))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions/abc", tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions/1/nope", tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodPatch, "/api/v1/subscriptions/1", tok, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, mux, http.MethodPatch, "/api/v1/subscriptions", tok, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions/1/test", tok, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, "{")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions", "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// A credential override (a Bark device key) is masked on read, and an edit
// that sends the mask back keeps the stored key.
func TestSubscriptionCredentialOverrideMaskedAndKept(t *testing.T) {
	db, mux, tok, _ := newSubAPI(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "bark", Type: "bark", ConfigJSON: `{"key":"team-key"}`, Enabled: true}))
	body := `{"Name":"李四","Channel":"bark","Overrides":{"key":"li-device"},"Enabled":true}`
	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, body)
	require.Equal(t, http.StatusCreated, w.Code, out)
	assert.Equal(t, map[string]any{"key": "***"}, out["Overrides"])
	id := int64(out["ID"].(float64))

	w, out = doJSON(t, mux, http.MethodGet, "/api/v1/subscriptions", tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	first := out["subscriptions"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{"key": "***"}, first["Overrides"])

	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/subscriptions/"+itoa(id), tok,
		`{"Name":"李四","Channel":"bark","Overrides":{"key":"***"},"Enabled":false}`)
	require.Equal(t, http.StatusOK, w.Code)
	got, err := db.GetSubscription(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "li-device", got.Overrides["key"], "the mask never overwrites the stored key")
	assert.False(t, got.Enabled)
}

func TestSubscriptionTestReportsFailures(t *testing.T) {
	db, mux, tok, _ := newSubAPI(t)
	srv := newNtfyServer(t)
	seedNtfy(t, db, srv)
	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, subBody)
	require.Equal(t, http.StatusCreated, w.Code)
	path := "/api/v1/subscriptions/" + itoa(int64(out["ID"].(float64))) + "/test"

	srv.status.Store(http.StatusInternalServerError)
	w, out = doJSON(t, mux, http.MethodPost, path, tok, "")
	assert.Equal(t, http.StatusBadGateway, w.Code, out)

	chs, err := db.ListChannels(context.Background())
	require.NoError(t, err)
	chs[0].Enabled = false
	require.NoError(t, db.UpdateChannel(context.Background(), &chs[0]))
	w, out = doJSON(t, mux, http.MethodPost, path, tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code, out)
}

// The per-person history view: ?subscription_id=N returns exactly the
// notifications that subscriber's ledger mentions, newest first; held and
// dropped shares count too (they are all "the person's notifications").
func TestNotificationsForSubscriptionView(t *testing.T) {
	db, mux, tok, _ := newSubAPI(t)
	srv := newNtfyServer(t)
	seedNtfy(t, db, srv)
	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, subBody)
	require.Equal(t, http.StatusCreated, w.Code)
	sid := int64(out["ID"].(float64))
	putNotif := func(id string) {
		ev := &bellapi.Event{ID: "ev-" + id, Source: "s", Type: "t", Severity: "warning", Title: id, DedupKey: id, FiredAt: time.Now()}
		require.NoError(t, db.InsertEvent(context.Background(), ev))
		require.NoError(t, db.InsertNotification(context.Background(), &store.Notification{ID: id, EventID: ev.ID, Severity: "warning", Title: id}))
	}
	putNotif("n-old")
	for _, r := range []struct {
		nid string
		out string
	}{{"n-1", "delivered"}, {"n-2", "held"}, {"n-3", "dropped:quiet"}} {
		putNotif(r.nid)
		require.NoError(t, db.InsertRecipient(context.Background(), store.Recipient{NotificationID: r.nid, SubscriptionID: sid, Outcome: r.out}))
	}

	w, out = doJSON(t, mux, http.MethodGet, "/api/v1/notifications?subscription_id="+itoa(sid), tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []any{"n-3", "n-2", "n-1"},
		mapArr(out["notifications"].([]any), "ID"), "newest first, all outcomes included, others excluded")

	w, out = doJSON(t, mux, http.MethodGet, "/api/v1/notifications?subscription_id=999", tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, out["notifications"])
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/notifications?subscription_id=abc", tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/notifications?subscription_id=-1", tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func mapArr(list []any, key string) []any {
	out := make([]any, 0, len(list))
	for _, m := range list {
		out = append(out, m.(map[string]any)[key])
	}
	return out
}
