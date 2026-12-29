package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/digest"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func sectionReq(t *testing.T, mux http.Handler, token, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	out := map[string]any{}
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	return w, out
}

// telemetry: GET masks header values; PUT validates + persists + mirrors;
// keep-if-masked survives the round-trip.
func TestSettingsTelemetryRoundTrip(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	w, got := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/telemetry",
		`{"enabled":true,"endpoint":"col:4317","protocol":"grpc","insecure":true,"sample_ratio":0.5,
		 "headers":{"authorization":"Bearer real-secret"}}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, got["restart_required"])

	// read back: header value masked
	w2, body := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/telemetry", "")
	require.Equal(t, http.StatusOK, w2.Code)
	hdrs, _ := body["headers"].(map[string]any)
	assert.Equal(t, "***", hdrs["authorization"], "header 值读侧掩码")

	// masked PUT keeps the stored secret
	w3, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/telemetry",
		`{"enabled":true,"endpoint":"col:4317","protocol":"http","insecure":false,"sample_ratio":1,
		 "headers":{"authorization":"***"}}`)
	require.Equal(t, http.StatusOK, w3.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "real-secret", "掩码回传保留原值")

	// invalid endpoint → 400, nothing written
	w4, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/telemetry",
		`{"enabled":true,"endpoint":"nohostport"}`)
	assert.Equal(t, http.StatusBadRequest, w4.Code)
}

// ingest: PUT persists switches and PRESERVES mqtt/webhook_tokens (nodes
// WriteSections would otherwise drop).
func TestSettingsIngestPreservesLists(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	// stash lists into the in-memory cfg (the yaml has none)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	seed := string(raw) + "\ningest:\n  webhook_tokens:\n    - token: keep-me-123\n      default_source: mibee-steward\n  alertmanager: true\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(seed), 0o600))

	w, got := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ingest", `{}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, got["restart_required"])

	after, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(after), "keep-me-123", "webhook 令牌列表不被清掉")
}

// render + retention: validation rejects garbage; good values persist.
func TestSettingsRenderRetention(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/render",
		`{"default_lang":"fr","timezone":"Asia/Shanghai"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w2, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/render",
		`{"default_lang":"en-US","timezone":"UTC"}`)
	require.Equal(t, http.StatusOK, w2.Code)

	w3, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/retention",
		`{"events":"45x"}`)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	w4, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/retention",
		`{"events":"45d","notifications":"0","deliveries":"30d"}`)
	require.Equal(t, http.StatusOK, w4.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "45d")
}

// hot password change: wrong current 403, short new 400, success persists
// the hash, kills the OLD token immediately and accepts the new password.
func TestChangePasswordHot(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	w, _ := sectionReq(t, mux, token, http.MethodPost, "/api/v1/auth/password",
		`{"current_password":"wrong","new_password":"new-pw-45678"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	w2, _ := sectionReq(t, mux, token, http.MethodPost, "/api/v1/auth/password",
		`{"current_password":"pw123","new_password":"short"}`)
	assert.Equal(t, http.StatusBadRequest, w2.Code)

	w3, got := sectionReq(t, mux, token, http.MethodPost, "/api/v1/auth/password",
		`{"current_password":"pw123","new_password":"new-pw-45678"}`)
	require.Equal(t, http.StatusOK, w3.Code)
	assert.Equal(t, true, got["relogin_required"])

	// old token is dead (signing key rotated)
	w4, _ := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/render", "")
	assert.Equal(t, http.StatusUnauthorized, w4.Code, "旧会话即刻失效")

	// new password logs in; hash persisted to yaml
	lw, lbody := sectionReq(t, mux, "", http.MethodPost, "/api/v1/auth/login", `{"password":"new-pw-45678"}`)
	require.Equal(t, http.StatusOK, lw.Code)
	newTok, _ := lbody["token"].(string)
	require.NotEmpty(t, newTok)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "seed", "新 bcrypt 已落盘（旧占位符被替换）")
}

// breaker knobs ride the ai settings round-trip (ADR-032 → ADR-035).
func TestSettingsAIBreakerFields(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai",
		`{"ai":{"daily_budget":50,"cache_ttl_seconds":300,"breaker_failure_threshold":5,"breaker_cooldown_seconds":120,
		  "decision":{"enabled":true,"embedded":true},
		  "providers":[{"name":"ds","base_url":"https://api.deepseek.com/v1","api_key":"***","model":"m","timeout_seconds":5}]},
		 "enrich":[]}`)
	require.Equal(t, http.StatusOK, w.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "breaker_failure_threshold: 5")
	assert.Contains(t, string(raw), "breaker_cooldown_seconds: 120")

	// out-of-range breaker → 400 via the shared validator
	w2, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai",
		`{"ai":{"daily_budget":50,"breaker_failure_threshold":99},"enrich":[]}`)
	assert.Equal(t, http.StatusBadRequest, w2.Code)
}

func TestSettingsAIRewriteRoundTrip(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	// PUT with rewrite + a legacy gates object: v0.3 removed AI pipeline
	// gates (#123), unknown fields are ignored and never persisted.
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai",
		`{"ai":{"daily_budget":50,
		  "decision":{"enabled":true,"embedded":true},
		  "gates":{"enabled":true,"shadow":true,"suppress":true,"aggregate":false,"dispatch":false,"min_confidence":0.85},
		  "rewrite":{"enabled":true,"instructions":"简洁中文，先结论后动作"},
		  "providers":[]},
		 "enrich":[]}`)
	require.Equal(t, http.StatusOK, w.Code)

	// persisted to yaml — rewrite yes, gates gone
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "gates:")
	assert.NotContains(t, string(raw), "suppress: true")
	assert.Contains(t, string(raw), "简洁中文，先结论后动作")

	// GET returns the same shape (snake_case wire format) without gates
	w2, body := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/ai", "")
	require.Equal(t, http.StatusOK, w2.Code)
	ai := body["ai"].(map[string]any)
	_, hasGates := ai["gates"]
	assert.False(t, hasGates, "v0.3 has no AI pipeline gates (#123)")
	rw := ai["rewrite"].(map[string]any)
	assert.Equal(t, true, rw["enabled"])
	assert.Contains(t, rw["instructions"], "简洁中文")
}

// channel health probe section: floor clamp rejects, valid cadence
// persists to the yaml and echoes back on GET.
func TestSettingsHealthCheck(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/health-check",
		`{"enabled":true,"interval_seconds":60}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "5 分钟下限（每次巡检都会给真实渠道发消息）")

	w2, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/health-check",
		`{"enabled":true,"interval_seconds":21600,"timeout_seconds":15}`)
	require.Equal(t, http.StatusOK, w2.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "interval_seconds: 21600")

	w3, first := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/health-check", "")
	require.Equal(t, http.StatusOK, w3.Code)
	assert.EqualValues(t, true, first["enabled"])
	assert.EqualValues(t, 21600, first["interval_seconds"])
}

// daily digest section: validation rejects, valid persists + echoes;
// the manual test endpoint is wired (runner present).
func TestSettingsDigest(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/digest",
		`{"enabled":true,"hour":25,"channels":["scout"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "hour 越界")
	w2, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/digest",
		`{"enabled":true,"hour":8,"channels":[]}`)
	assert.Equal(t, http.StatusBadRequest, w2.Code, "启用时渠道不能为空")

	w3, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/digest",
		`{"enabled":true,"hour":8,"channels":["scout","feishu-ops"],"min_count":1}`)
	require.Equal(t, http.StatusOK, w3.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "min_count: 1")

	w4, got := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/digest", "")
	require.Equal(t, http.StatusOK, w4.Code)
	assert.EqualValues(t, 8, got["hour"])
	chs, _ := got["channels"].([]any)
	assert.Len(t, chs, 2)

	w5, _ := sectionReq(t, mux, token, http.MethodPost, "/api/v1/settings/digest/test", "")
	assert.Equal(t, http.StatusServiceUnavailable, w5.Code, "测试实例未接 runner→503（装配态）")
}

// TestDigestTestEndpointReportsOutcome pins the honest test-button response:
// {"status":"sent"} only when the tick really delivered, otherwise
// {"status":"skipped","reason":...} for the UI to surface.
func TestDigestTestEndpointReportsOutcome(t *testing.T) {
	db, _, _ := newTestAPI(t) // full mux, but no digest runner wired yet
	// one notification in yesterday's window, but no channels exist.
	// Anchor to the digest's calendar (Asia/Shanghai), not a fixed offset:
	// the window is [yesterday 00:00, today 00:00) local, and "now − 26h"
	// falls two days back whenever the local time is before 02:00 — the row
	// then leaves the window and the runner reports min_count (CI failed at
	// 00:22 local). Yesterday noon is inside the window at any time of day.
	yday := time.Now().In(time.FixedZone("CST", 8*3600))
	yday = time.Date(yday.Year(), yday.Month(), yday.Day(), 12, 0, 0, 0, yday.Location()).AddDate(0, 0, -1)
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: "ev-dt1", Source: "mibee-nvr", Type: "t", Severity: "error",
		Title: "t", DedupKey: "dk-dt", FiredAt: yday, CreatedAt: yday}))
	require.NoError(t, db.InsertNotification(context.Background(), &store.Notification{
		ID: "n-dt1", EventID: "ev-dt1", Severity: "error", Source: "mibee-nvr", Title: "t", Body: "b", CreatedAt: yday}))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	am := auth.New(hash, "test")
	runner := digest.NewRunner(db, "Asia/Shanghai", slog.Default(),
		func() digest.Config {
			return digest.Config{Enabled: true, Hour: 8, Channels: []string{"sink"}, MinCount: 0}
		})
	h2 := New(Config{DB: db, Hub: NewHub(8), Password: hash, Auth: am, DigestTick: runner.Tick})
	mux := http.NewServeMux()
	h2.Register(mux)
	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	lw := httptest.NewRecorder()
	mux.ServeHTTP(lw, login)
	require.Equal(t, http.StatusOK, lw.Code)
	var lr struct{ Token string }
	require.NoError(t, json.Unmarshal(lw.Body.Bytes(), &lr))

	// no channels exist → the real runner reports no_channel, not "sent"
	w, got := sectionReq(t, mux, lr.Token, http.MethodPost, "/api/v1/settings/digest/test", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "skipped", got["status"])
	assert.Equal(t, "no_channel", got["reason"])
}

// #116: enrich.disabled round-trips both directions (was dropped by the DTO,
// resurrecting disabled external enrichers on the next restart) and masked
// credentials survive provider/enricher renames via stable id / endpoint match.
func TestSettingsAIEnrichDisabledAndRenameKeepSecrets(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	put := `{"ai":{"daily_budget":50,"providers":[
	  {"id":"p1","name":"ds","base_url":"https://api.deepseek.com/v1","api_key":"real-key-p1","model":"m1"}]},
	  "enrich":[
	  {"id":"e1","name":"tagger","url":"http://127.0.0.1:9/e","headers":{"Authorization":"Bearer real-h1"},"timeout_seconds":5,"stage":"pre_dispatch","disabled":true}]}`
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai", put)
	require.Equal(t, http.StatusOK, w.Code)

	_, got := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/ai", "")
	assert.Equal(t, true, got["enrich"].([]any)[0].(map[string]any)["disabled"], "disabled visible in GET")
	ai := got["ai"].(map[string]any)
	prov := ai["providers"].([]any)[0].(map[string]any)
	assert.Equal(t, "p1", prov["id"])
	assert.Equal(t, "***", prov["api_key"])

	// rename provider (id kept) + enricher (id kept) echoing masked secrets
	put2 := `{"ai":{"daily_budget":50,"providers":[
	  {"id":"p1","name":"ds-renamed","base_url":"https://api.deepseek.com/v1","api_key":"***","model":"m1"}]},
	  "enrich":[
	  {"id":"e1","name":"tagger-renamed","url":"http://127.0.0.1:9/e","headers":{"Authorization":"***"},"timeout_seconds":5,"stage":"pre_dispatch","disabled":true}]}`
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai", put2)
	require.Equal(t, http.StatusOK, w.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "real-key-p1", "provider secret survives rename via stable id")
	assert.Contains(t, string(raw), "real-h1", "enrich header secret survives rename via stable id")
	assert.Contains(t, string(raw), "disabled: true", "disabled enricher stays disabled after save")
	assert.Contains(t, string(raw), "ds-renamed")

	// rename WITHOUT an id: fallback matches old provider by base_url+model
	put3 := `{"ai":{"daily_budget":50,"providers":[
	  {"name":"ds-third","base_url":"https://api.deepseek.com/v1","api_key":"***","model":"m1"}]},"enrich":[]}`
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ai", put3)
	require.Equal(t, http.StatusOK, w.Code)
	raw, err = os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "real-key-p1", "hidden provider rename without id still preserves the secret")
}

// #116: concurrent settings PUTs and digest/render reads stay race-free
// (run under -race in CI) and never lose an update.
func TestConcurrentSettingsWrites(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	var wg sync.WaitGroup
	bodies := []struct{ path, body string }{
		{"/api/v1/settings/render", `{"default_lang":"en-US","timezone":"UTC"}`},
		{"/api/v1/settings/digest", `{"enabled":false,"hour":7,"channels":[],"min_count":1}`},
		{"/api/v1/settings/retention", `{"events":"14d","notifications":"60d","deliveries":"14d","stale_sources":"14d"}`},
		{"/api/v1/settings/health-check", `{"enabled":false,"interval_seconds":600,"timeout_seconds":10}`},
	}
	for round := 0; round < 3; round++ {
		for _, b := range bodies {
			wg.Add(1)
			go func(path, body string) {
				defer wg.Done()
				w, _ := sectionReq(t, mux, token, http.MethodPut, path, body)
				assert.Equal(t, http.StatusOK, w.Code)
			}(b.path, b.body)
		}
	}
	wg.Wait()
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "en-US")
	assert.Contains(t, string(raw), "14d")
	st, err := os.Stat(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
}
