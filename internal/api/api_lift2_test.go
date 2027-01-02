package api

// 覆盖率提升批次 2：settings 各分区的守卫分支（405/no_config）、
// health-check 与 digest 的校验分支、changePassword 守卫、
// digest 试发按钮双态、diskIngest 的磁盘回退路径。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/digest"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

var settingsSections = []string{
	"/api/v1/settings/telemetry",
	"/api/v1/settings/ingest",
	"/api/v1/settings/render",
	"/api/v1/settings/retention",
	"/api/v1/settings/health-check",
	"/api/v1/settings/digest",
}

func TestSettingsSectionsMethodGuards(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)
	for _, p := range settingsSections {
		w, body := sectionReq(t, mux, token, http.MethodPatch, p, `{}`)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, p)
		errMap, _ := body["error"].(map[string]any)
		require.NotNil(t, errMap, p)
		assert.Contains(t, errMap["code"], "method", p)
	}
	// digest 试发按钮是 POST-only
	w, _ := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/digest/test", "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestSettingsSectionsNoConfigGuard(t *testing.T) {
	// 未接线的 handler：authed 包装会先 401，因此直调各 section handler 验证 no_config
	bare := New(Config{Hub: NewHub(8)})
	type sec struct {
		name string
		call func(w http.ResponseWriter, r *http.Request)
	}
	sections := []sec{
		{"telemetry", bare.settingsTelemetry},
		{"ingest", bare.settingsIngest},
		{"render", bare.settingsRender},
		{"retention", bare.settingsRetention},
		{"health-check", bare.settingsHealthCheck},
		{"digest", bare.settingsDigest},
	}
	for _, s := range sections {
		for _, m := range []string{http.MethodGet, http.MethodPut} {
			w := httptest.NewRecorder()
			s.call(w, httptest.NewRequest(m, "/api/v1/settings/"+s.name, strings.NewReader(`{}`)))
			assert.Equal(t, http.StatusInternalServerError, w.Code, s.name+" "+m)
			assert.Contains(t, w.Body.String(), "no_config", s.name+" "+m)
		}
	}
	// changePassword 无接线同样 500
	w := httptest.NewRecorder()
	bare.changePassword(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/password",
		strings.NewReader(`{"current_password":"x","new_password":"yyyyyyyy"}`)))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestSettingsHealthCheckValidation(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)

	// 启用时间隔必须 ≥300s（JSON 信封里 > 转义为 \u003e，断言用纯文字）
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/health-check",
		`{"enabled":true,"interval_seconds":60,"timeout_seconds":5}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "300 when enabled")

	// 间隔上限 7d
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/health-check",
		`{"enabled":false,"interval_seconds":604801,"timeout_seconds":5}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "604800")

	// 合法值落盘并回读
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/health-check",
		`{"enabled":true,"interval_seconds":600,"timeout_seconds":10}`)
	require.Equal(t, http.StatusOK, w.Code)
	w2, body := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/health-check", "")
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, true, body["enabled"])
}

func TestSettingsDigestValidation(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)

	cases := []struct {
		body string
		want string
	}{
		{`{"enabled":true,"hour":24,"channels":["a"]}`, "hour"},
		{`{"enabled":true,"hour":8,"channels":[]}`, "channels must not be empty"},
		{`{"enabled":false,"hour":8,"channels":["a"],"min_count":1001}`, "min_count"},
	}
	for _, c := range cases {
		w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/digest", c.body)
		assert.Equal(t, http.StatusBadRequest, w.Code, c.body)
		assert.Contains(t, w.Body.String(), c.want)
	}
}

// 模板渠道不能收日报：digest 校验读 handler 自己的 db，因此自建接线。
func TestSettingsDigestRejectsTemplateChannel(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "dg2.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	createChannelRow(t, db, "tmpl2", "gotify", store.ChannelModeTemplate, `{}`)

	cfgPath := filepath.Join(t.TempDir(), "bell-digest.yaml")
	seed := "auth:\n  password_hash: \"$2a$10$seed\"\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(seed), 0o600))
	base, err := config.Load(cfgPath)
	require.NoError(t, err)
	h := New(Config{DB: db, Hub: NewHub(8), BaseCfg: &base, CfgPath: cfgPath})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/digest",
		strings.NewReader(`{"enabled":true,"hour":8,"channels":["tmpl2"]}`))
	h.settingsDigest(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "template_channel")
}

func TestChangePasswordGuards(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)

	// 当前密码错误 → 403 wrong_current
	w, body := sectionReq(t, mux, token, http.MethodPost, "/api/v1/auth/password",
		`{"current_password":"WRONG","new_password":"newpw12345"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	errMap, _ := body["error"].(map[string]any)
	require.NotNil(t, errMap)
	assert.Contains(t, errMap["code"], "wrong_current")

	// 新密码过短 → 400 too_short（当前密码正确：newSettingsAPI 种子是 pw123）
	w, body = sectionReq(t, mux, token, http.MethodPost, "/api/v1/auth/password",
		`{"current_password":"pw123","new_password":"short"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	errMap, _ = body["error"].(map[string]any)
	require.NotNil(t, errMap)
	assert.Contains(t, errMap["code"], "too_short")

	// 方法守卫
	w, _ = sectionReq(t, mux, token, http.MethodGet, "/api/v1/auth/password", "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestSettingsDigestTestButton(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)

	// runner 未接线 → 503
	w, body := sectionReq(t, mux, token, http.MethodPost, "/api/v1/settings/digest/test", "")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	errMap, _ := body["error"].(map[string]any)
	require.NotNil(t, errMap)
	assert.Contains(t, errMap["code"], "no_runner")

	// 接线 digestTick：双态透传
	h := New(Config{Hub: NewHub(8), DigestTick: func(_ context.Context, manual bool) digest.TickResult {
		assert.True(t, manual, "试发按钮必须走 manual 路径")
		return digest.TickResult{Sent: true, Count: 3}
	}})
	rec := httptest.NewRecorder()
	h.settingsDigestTest(rec, httptest.NewRequest(http.MethodPost, "/api/v1/settings/digest/test", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"sent"`)

	h2 := New(Config{Hub: NewHub(8), DigestTick: func(_ context.Context, _ bool) digest.TickResult {
		return digest.TickResult{Sent: false, Skipped: "quiet_hours", Count: 0}
	}})
	rec2 := httptest.NewRecorder()
	h2.settingsDigestTest(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/settings/digest/test", nil))
	require.Equal(t, http.StatusOK, rec2.Code)
	assert.Contains(t, rec2.Body.String(), "quiet_hours")
}

func TestDiskIngestFallbacks(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)

	// 快乐路径：GET 返回磁盘上的计数（种子 yaml 无 ingest 节 → 0/0）
	w, body := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/ingest", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, float64(0), body["mqtt_brokers"])

	// 直接调 diskIngest 的两条回退分支：yaml 损坏 / 文件消失
	h := New(Config{BaseCfg: &config.Config{}, CfgPath: cfgPath})
	require.NoError(t, os.WriteFile(cfgPath, []byte("{{{not-yaml"), 0o600))
	mqtt, tokens := h.diskIngest()
	assert.Empty(t, mqtt)
	assert.Empty(t, tokens)

	require.NoError(t, os.Remove(cfgPath))
	mqtt, tokens = h.diskIngest()
	assert.Empty(t, mqtt)
	assert.Empty(t, tokens)
}

func TestIngestPUTPersistBranch(t *testing.T) {
	mux, token, cfgPath := newSettingsAPI(t)
	// ingest PUT：空体落盘（列表保真由既有测试覆盖，这里补 PUT 持久化分支本身）
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ingest", `{}`)
	require.Equal(t, http.StatusOK, w.Code)
	raw, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "ingest:")

	// 坏 JSON → 400
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/ingest", "{bad")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSilencesFederatedDeleteHook(t *testing.T) {
	db, _, _ := newTestAPI(t)

	// 联邦静默删除走 onSilenceFederated 钩子
	var fedOp string
	h2 := New(Config{DB: db, Hub: NewHub(8),
		OnSilenceFederated: func(op string, s store.Silence) { fedOp = op }})
	sil := &store.Silence{Match: rule.Match{}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: "fed", CreatedBy: "t", Federated: true}
	require.NoError(t, db.InsertSilence(context.Background(), sil))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/silences/"+strconv.FormatInt(sil.ID, 10), nil)
	h2.silencesByID(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "delete", fedOp, "联邦静默删除应触发 federated 钩子")
}
