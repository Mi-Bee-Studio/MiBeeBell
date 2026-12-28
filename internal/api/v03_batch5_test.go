package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRouteAuthAPI(t *testing.T) (*store.DB, http.Handler, string) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "b5.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	am := auth.New(hash, "b5")
	am.Reset(hash)
	tok, err := am.IssueToken()
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: NewHub(16), Password: hash, Auth: am, IngestTokens: webhook.NewRegistry()})
	mux := http.NewServeMux()
	h.Register(mux)
	return db, mux, tok
}

// #128: schedule/timezone/grace/expected_source_ref round-trip (both alias
// and heartbeat_* names), validation, and PUT omission preserves schedule.
func TestHeartbeatScheduleAPI(t *testing.T) {
	_, mux, tok := newRouteAuthAPI(t)
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/ingest-tokens", tok,
		`{"name":"hb","token":"tok-hb-sched-0001","default_source":"nvr","heartbeat_timeout_s":0,"schedule":"cron:0 9 * * *","timezone":"Asia/Shanghai","grace_period_s":1800,"missed_n":2,"expected_source_ref":"host-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	_, body := get(t, mux, tok, "/api/v1/ingest-tokens")
	list := body["tokens"].([]any)
	require.Len(t, list, 1)
	hb := list[0].(map[string]any)["heartbeat"].(map[string]any)
	assert.Equal(t, "cron:0 9 * * *", hb["schedule"])
	assert.Equal(t, "Asia/Shanghai", hb["timezone"])
	assert.EqualValues(t, 1800, hb["grace_period_s"])
	assert.EqualValues(t, 2, hb["missed_n"])
	assert.Equal(t, "host-1", hb["expected_source_ref"])

	// invalid schedule/timezone/grace → 400
	for _, bad := range []string{
		`{"name":"bad","token":"tok-hb-bad-00001","heartbeat_schedule":"cron:bad"}`,
		`{"name":"bad","token":"tok-hb-bad-00002","heartbeat_schedule":"interval:5m","heartbeat_timezone":"Mars/Phobos"}`,
		`{"name":"bad","token":"tok-hb-bad-00003","heartbeat_grace_s":999999}`,
	} {
		w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/ingest-tokens", tok, bad)
		assert.Equal(t, http.StatusBadRequest, w.Code, bad)
	}

	// PUT without schedule fields keeps the stored schedule
	var id int64
	for _, x := range list {
		id = int64(x.(map[string]any)["id"].(float64))
	}
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/ingest-tokens/"+itoa(id), tok, `{"name":"hb2","default_source":"nvr","protocols":["webhook"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, body = get(t, mux, tok, "/api/v1/ingest-tokens")
	hb = body["tokens"].([]any)[0].(map[string]any)["heartbeat"].(map[string]any)
	assert.Equal(t, "cron:0 9 * * *", hb["schedule"], "omitted schedule must not be wiped")
}

// #130: inhibition rules CRUD + mute intervals referenced by silence and
// subscription quiet hours.
func TestInhibitionsAndMuteIntervalsAPI(t *testing.T) {
	db, mux, tok := newRouteAuthAPI(t)
	ch := &store.Channel{Name: "c1", Type: "webhook", ConfigJSON: `{"url":"http://127.0.0.1:1/x"}`, Enabled: true, Mode: store.ChannelModeBroadcast}
	require.NoError(t, db.InsertChannel(context.Background(), ch))

	w, out := doJSON(t, mux, http.MethodPost, "/api/v1/inhibitions", tok,
		`{"name":"host","source_match":{"source":"host"},"triggers_on":{"type":"host.down"},"suppress_match":{"type":"disk.full"},"expires_after_s":120}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	id := int64(out["id"].(float64))
	assert.Equal(t, float64(120), out["expires_after_s"])

	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/inhibitions", tok, `{"name":"empty","triggers_on":{}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	_, list := get(t, mux, tok, "/api/v1/inhibitions")
	assert.Len(t, list["inhibitions"].([]any), 1)
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/inhibitions/"+itoa(id), tok, `{"name":"host2","triggers_on":{"type":"host.down"},"suppress_match":{"type":"disk.full"},"expires_after_s":60}`)
	require.Equal(t, http.StatusOK, w.Code)
	_, audit := get(t, mux, tok, "/api/v1/inhibitions/audit")
	assert.Equal(t, []any{}, audit["audit"])
	w, _ = doJSON(t, mux, http.MethodDelete, "/api/v1/inhibitions/"+itoa(id), tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/inhibitions/"+itoa(id), tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// mute interval CRUD
	w, iv := doJSON(t, mux, http.MethodPost, "/api/v1/mute-intervals", tok, `{"name":"night","cron_expr":"23:00-06:00","timezone":"Asia/Shanghai","exceptions":["2026-12-31"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	ivID := int64(iv["id"].(float64))
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/mute-intervals", tok, `{"name":"bad","cron_expr":"25:00-01:00"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	_, ivs := get(t, mux, tok, "/api/v1/mute-intervals")
	assert.Len(t, ivs["mute_intervals"].([]any), 1)

	// silence referencing @night works; unknown @nope rejected
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/silences", tok, `{"match":{"source":"nvr"},"cron":"@night","comment":"named"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/silences", tok, `{"match":{"source":"nvr"},"cron":"@nope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// subscription quiet hours referencing @night works; unknown rejected
	subBody := `{"Name":"night-shift","Match":{"source":"nvr"},"Channel":"c1","QuietHours":"@night","Enabled":true}`
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, subBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	badSub := `{"Name":"bad","Match":{},"Channel":"c1","QuietHours":"@nope","Enabled":true}`
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/subscriptions", tok, badSub)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/mute-intervals/"+itoa(ivID), tok, `{"name":"night","cron_expr":"22:00-07:00","timezone":"UTC"}`)
	require.Equal(t, http.StatusOK, w.Code)
	w, _ = doJSON(t, mux, http.MethodDelete, "/api/v1/mute-intervals/"+itoa(ivID), tok, "")
	require.Equal(t, http.StatusOK, w.Code)
}

// #130: rules export → import round-trip zero diff, apply updates, unknown
// channels reported; batch preview dry-run returns per-rule results.
func TestRulesExportImportAndBatchPreview(t *testing.T) {
	db, mux, tok := newRouteAuthAPI(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{Name: "c1", Type: "webhook", ConfigJSON: `{"url":"http://127.0.0.1:1/x"}`, Enabled: true, Mode: store.ChannelModeBroadcast}))
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/rules", tok, `{"name":"r1","match":{"source":"nvr","tags":{"zone":"lab"}},"channels":["c1"],"priority":50,"cooldown_seconds":120}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/rules", tok, `{"name":"r2","match":{"type":"x"},"channels":["c1"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// export JSON + YAML
	wx, _ := get(t, mux, tok, "/api/v1/rules/export")
	require.Equal(t, http.StatusOK, wx.Code)
	var bundle map[string]any
	require.NoError(t, json.Unmarshal(wx.Body.Bytes(), &bundle))
	assert.Len(t, bundle["rules"].([]any), 2)
	wy, _ := get(t, mux, tok, "/api/v1/rules/export?format=yaml")
	require.Equal(t, http.StatusOK, wy.Code)
	assert.Contains(t, wy.Header().Get("Content-Type"), "yaml")

	// import same JSON → unchanged (zero diff)
	w, rep := doJSON(t, mux, http.MethodPost, "/api/v1/rules/import", tok, wx.Body.String())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, rep["unchanged"].([]any), 2, "export round-trips with zero diff")
	assert.Empty(t, rep["errors"].([]any))

	// dry-run with an update + create + unknown channel
	mod := strings.Replace(wx.Body.String(), `"Name":"r2"`, `"Name":"r2-renamed"`, 1)
	mod = strings.Replace(mod, `"Priority":50`, `"Priority":10`, 1)
	mod = strings.Replace(mod, `{"Name":"r2-renamed"`, `{"Name":"r2-renamed"`, 1)
	// craft a simpler explicit bundle to avoid brittle string surgery
	explicit := `{"rules":[
		{"name":"r1","match":{"source":"nvr","tags":{"zone":"lab"}},"channels":["c1"],"priority":10,"cooldown_seconds":120,"dedup_seconds":60,"persist_filter":1,"notify_resolved":true,"enabled":true},
		{"name":"r3","match":{"source":"new"},"channels":["c1"],"priority":100,"cooldown_seconds":300,"dedup_seconds":60,"persist_filter":1,"notify_resolved":true,"enabled":true},
		{"name":"bad","match":{},"channels":["missing"],"priority":100}
	]}`
	w, rep = doJSON(t, mux, http.MethodPost, "/api/v1/rules/import?dry_run=1", tok, explicit)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, true, rep["dry_run"])
	assert.Contains(t, rep["updated"].([]any), "r1")
	assert.Contains(t, rep["created"].([]any), "r3")
	assert.NotEmpty(t, rep["errors"].([]any))
	// apply it
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/rules/import", tok, explicit)
	require.Equal(t, http.StatusOK, w.Code)
	rs, _ := db.ListRules(context.Background())
	names := map[string]bool{}
	for _, r := range rs {
		names[r.Name] = true
	}
	assert.True(t, names["r1"] && names["r3"])

	// batch preview: valid + invalid entry
	w, pv := doJSON(t, mux, http.MethodPost, "/api/v1/rules/preview", tok, `{"rules":[{"name":"a","match":{"source":"nvr"}},{"name":"bad","match":{"expr":"1 +"}}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	results := pv["results"].([]any)
	require.Len(t, results, 2)
	assert.NotEmpty(t, results[0].(map[string]any)["preview"])
	assert.NotEmpty(t, results[1].(map[string]any)["error"])
}

// #129: Apprise URL import creates channels, unsupported URLs reported;
// export produces bell:// URLs (masked by default); notify sends custom text.
func TestChannelImportExportNotify(t *testing.T) {
	db, mux, tok := newRouteAuthAPI(t)
	// fake webhook target for notify
	var gotBody string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	// bell://webhook with URL-encoded target
	bellURL := "bell://webhook?url=" + strings.ReplaceAll(target.URL+"/hook", ":", "%3A")
	lines := []byte("discord://id/tok\n" + bellURL + "\ngotify://host/tok\n")
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/import", strings.NewReader(string(lines)))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rep map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.Equal(t, false, rep["dry_run"], "default applies imports")
	assert.Len(t, rep["channels"].([]any), 2)
	assert.Len(t, rep["created"].([]any), 2)
	assert.NotEmpty(t, rep["unsupported"].([]any))

	// exported URLs mask secrets unless include_secrets=1
	_, exp := get(t, mux, tok, "/api/v1/channels/export?include_secrets=1")
	urls := exp["urls"].([]any)
	require.Len(t, urls, 2)
	joined := ""
	for _, u := range urls {
		joined += u.(string) + "\n"
	}
	assert.Contains(t, joined, "bell://webhook")
	assert.Contains(t, joined, "bell://discord_webhook")
	_, masked := get(t, mux, tok, "/api/v1/channels/export")
	firstMasked := masked["urls"].([]any)[0].(string)
	assert.NotContains(t, firstMasked, "tok", "capability URL secret masked")
	assert.Contains(t, firstMasked, "%2A%2A%2A")
	// second import skips existing names and reports warnings
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/channels/import", strings.NewReader(string(lines)))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.NotEmpty(t, rep["warnings"].([]any))

	// find the webhook channel name and send a custom notification
	cs, _ := db.ListChannels(context.Background())
	var hookName string
	for _, c := range cs {
		if c.Type == "webhook" {
			hookName = c.Name
		}
	}
	require.NotEmpty(t, hookName)
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/channels/"+hookName+"/notify", tok, `{"title":"deploy done","body":"v0.3","severity":"warning"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, gotBody, "deploy done")
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/channels/"+hookName+"/notify", tok, `{"title":"","body":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/channels/nope/notify", tok, `{"title":"x"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/channels/"+hookName+"/notify", tok, `{"title":"x","severity":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// /api/v1/import dry-run alertmanager report
	am := `route:
  receiver: ops
  routes:
    - receiver: ops
      match:
        severity: error
escalation: none
`
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/import?format=alertmanager", strings.NewReader(am))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var imp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &imp))
	assert.Equal(t, "alertmanager", imp["format"])
	assert.NotEmpty(t, imp["rules"].([]any))
	assert.NotEmpty(t, imp["warnings"].([]any))
}

// helper referenced by tests: ensure os import used (cli file check) — compile guard.
var _ = os.Getenv
var _ = time.Now

// Additional branch coverage for import/dry-run and single-resource routes.
func TestBatch5ExtraBranches(t *testing.T) {
	_, mux, tok := newRouteAuthAPI(t)
	// channels import dry-run via JSON body; JSON items list
	w, _ := doJSON(t, mux, http.MethodPost, "/api/v1/channels/import", tok, `{"urls":["ntfy://ntfy.example/ops"],"items":[{"url":"bell://webhook?url=http%3A%2F%2F127.0.0.1%3A1%2Fx","name":"hook"}],"dry_run":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rep map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.Equal(t, true, rep["dry_run"])
	assert.Empty(t, rep["created"].([]any))

	// apply via /api/v1/import channels format
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/import?format=channels&apply=1", strings.NewReader("discord://id/tok\n"))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.Len(t, rep["created_channels"].([]any), 1)

	// channels/import dry_run via query
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/channels/import?dry_run=1", strings.NewReader("ntfy://n.example/ops\n"))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// rules YAML import (dry run) + export yaml
	yamlRules := "version: 1\nrules:\n  - name: yamlrule\n    match:\n      source: nvr\n    channels: [discord_webhook-import-1]\n"
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/rules/import?dry_run=1", strings.NewReader(yamlRules))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.Contains(t, rep["created"].([]any), "yamlrule")
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/rules/import", strings.NewReader(yamlRules))
	req.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	we := httptest.NewRecorder()
	reqe := httptest.NewRequest(http.MethodGet, "/api/v1/rules/export?format=yaml", nil)
	reqe.Header.Set("Authorization", "Bearer "+tok)
	mux.ServeHTTP(we, reqe)
	require.Equal(t, http.StatusOK, we.Code)
	assert.Contains(t, we.Body.String(), "yamlrule")

	// single-resource routes & errors
	w, iv := doJSON(t, mux, http.MethodPost, "/api/v1/mute-intervals", tok, `{"name":"m1","cron_expr":"01:00-02:00"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	id := int64(iv["id"].(float64))
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/mute-intervals/"+itoa(id), tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/mute-intervals/"+itoa(id), tok, `{"name":"m1","cron_expr":"bad"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/mute-intervals/9999", tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/mute-intervals/9999", tok, `{"name":"x","cron_expr":"01:00-02:00"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)

	w, inh := doJSON(t, mux, http.MethodPost, "/api/v1/inhibitions", tok, `{"name":"i1","source_match":{"source":"h"},"triggers_on":{"type":"down"},"suppress_match":{"type":"disk"}}`)
	require.Equal(t, http.StatusCreated, w.Code)
	iid := int64(inh["id"].(float64))
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/inhibitions/"+itoa(iid), tok, "")
	require.Equal(t, http.StatusOK, w.Code)
	w, _ = doJSON(t, mux, http.MethodPut, "/api/v1/inhibitions/"+itoa(iid), tok, `{"name":"i1","triggers_on":{},"suppress_match":{"type":"x"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/inhibitions/9999", tok, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	// wrong methods / bad ids
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/inhibitions/audit", tok, `{}`)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/inhibitions/abc", tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/mute-intervals/abc", tok, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/mute-intervals", tok, `{"name":"bad name","cron_expr":"01:00-02:00"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	// rules preview GET / bad body
	w, _ = doJSON(t, mux, http.MethodGet, "/api/v1/rules/preview", tok, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	// channels export / notify on template/missing
	w, _ = doJSON(t, mux, http.MethodPost, "/api/v1/channels/missing/notify", tok, `{"title":"x"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
}
