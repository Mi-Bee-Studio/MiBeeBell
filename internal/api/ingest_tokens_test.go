package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/hook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tokensMux builds a logged-in mux with a hot registry wired (ADR-034).
func tokensMux(t *testing.T) (http.Handler, *webhook.Registry) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "tok.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	reg := webhook.NewRegistry()
	h := New(Config{DB: db, Hub: NewHub(64), Password: hash,
		Auth: auth.New(hash, "test"), IngestTokens: reg})
	mux := http.NewServeMux()
	h.Register(mux)
	// mount the real ingest endpoint against the same registry: hot-effect
	// assertions hit it directly (bad-body requests never publish events)
	mux.Handle("/hook/", hook.New(reg, dropPublisher{}, "test"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	return mux, reg
}

func tokensRequest(t *testing.T, mux http.Handler, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+loginFor(t, mux))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	out := map[string]any{}
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	return w, out
}

// Full lifecycle: create (full token once + hot) → list (masked) →
// hot ingest accepts the new token instantly → update → delete → hot 404.
func TestIngestTokensLifecycle(t *testing.T) {
	mux, reg := tokensMux(t)

	// create with a caller-chosen token
	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"steward","token":"tok-lifecycle-9","default_source":"mibee-steward"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, "tok-lifecycle-9", created["token"], "创建响应回完整 token（仅此一次）")
	assert.EqualValues(t, 1, created["id"])
	assert.Equal(t, 1, reg.Len(), "注册表热生效")

	// hot: the ingest endpoint accepts the token right now (bad body → 400
	// proves the token resolved, without fabricating an event)
	ing := httptest.NewRequest(http.MethodPost, "/hook/tok-lifecycle-9", strings.NewReader("{bad"))
	iw := httptest.NewRecorder()
	mux.ServeHTTP(iw, ing)
	assert.Equal(t, http.StatusBadRequest, iw.Code, "新令牌立即可摄取（未重启）")

	// list masks the token
	w, list := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	require.Equal(t, http.StatusOK, w.Code)
	rows, _ := list["tokens"].([]any)
	require.Len(t, rows, 1)
	row, _ := rows[0].(map[string]any)
	assert.Equal(t, "***le-9", row["token"], "列表掩码，只见尾 4 位")
	assert.NotContains(t, w.Body.String(), "tok-lifecycle-9")

	// auto-generated token: create without token value
	w2, created2 := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"auto","default_source":"mibee-nvr"}`)
	require.Equal(t, http.StatusCreated, w2.Code)
	tok2, _ := created2["token"].(string)
	assert.True(t, strings.HasPrefix(tok2, "bell-") && len(tok2) > 20, "自动生成安全随机 token")

	// duplicate token → 409
	w3, _ := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"dup","token":"tok-lifecycle-9"}`)
	assert.Equal(t, http.StatusConflict, w3.Code)

	// bad manual token (too short / URL-hostile chars) → 400
	w4, _ := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens", `{"token":"a/b c"}`)
	assert.Equal(t, http.StatusBadRequest, w4.Code)

	// update metadata (source change re-keys the registry entry)
	w5, _ := tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/1",
		`{"name":"steward-prod","default_source":"mibee-steward"}`)
	require.Equal(t, http.StatusOK, w5.Code)
	src, ok := reg.Source("tok-lifecycle-9")
	require.True(t, ok)
	assert.Equal(t, "mibee-steward", src)

	// heartbeat timeout round-trip: clamp on create + list echo
	wHB, _ := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"watched","token":"tok-hb-api-00001","default_source":"mibee-nvr","heartbeat_timeout_s":300}`)
	require.Equal(t, http.StatusCreated, wHB.Code)
	wHB2, _ := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"bad","token":"tok-hb-api-00002","heartbeat_timeout_s":99999999}`)
	assert.Equal(t, http.StatusBadRequest, wHB2.Code, "超时上限 7 天防呆")
	wList, listHB := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	require.Equal(t, http.StatusOK, wList.Code)
	var found map[string]any
	for _, r := range listHB["tokens"].([]any) {
		if m, _ := r.(map[string]any); m != nil && m["name"] == "watched" {
			found = m
		}
	}
	require.NotNil(t, found, "监护令牌在列表中")
	hb, _ := found["heartbeat"].(map[string]any)
	require.NotNil(t, hb)
	assert.EqualValues(t, 300, hb["timeout_s"])
	assert.Equal(t, "ok", hb["state"], "未心跳前状态 ok（无基线不告警）")

	// delete → hot removal
	w6, _ := tokensRequest(t, mux, http.MethodDelete, "/api/v1/ingest-tokens/1", "")
	require.Equal(t, http.StatusOK, w6.Code)
	_, ok = reg.Source("tok-lifecycle-9")
	assert.False(t, ok, "删除即时生效")
	ing2 := httptest.NewRequest(http.MethodPost, "/hook/tok-lifecycle-9", strings.NewReader("{bad"))
	iw2 := httptest.NewRecorder()
	mux.ServeHTTP(iw2, ing2)
	assert.Equal(t, http.StatusNotFound, iw2.Code)

	// delete missing → 404
	w7, _ := tokensRequest(t, mux, http.MethodDelete, "/api/v1/ingest-tokens/999", "")
	assert.Equal(t, http.StatusNotFound, w7.Code)
}

// dropPublisher satisfies webhook.Publisher without touching the bus.
type dropPublisher struct{}

func (dropPublisher) Publish(*bellapi.Event) {}

// per-token protocol sets: create defaults to webhook-only (the MiBee
// internal envelope), unknown protocol keys are dropped, the registry
// re-keys hot on PUT, and the JWT-gated reveal endpoint returns the full
// value for rows whose create-time one-shot display is long gone.
func TestIngestTokenProtocolsAndReveal(t *testing.T) {
	mux, reg := tokensMux(t)

	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"mibee-x","token":"tok-proto-a-0001","default_source":"mibee"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, []any{"webhook"}, created["protocols"], "缺省只启用内部信封协议")

	w2, created2 := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"ops","token":"tok-proto-b-0002","protocols":["grafana","bogus","dingtalk","grafana"]}`)
	require.Equal(t, http.StatusCreated, w2.Code)
	assert.Equal(t, []any{"grafana", "dingtalk"}, created2["protocols"], "未知键丢弃、去重保序")

	entry, ok := reg.FullEntry("tok-proto-b-0002")
	require.True(t, ok)
	assert.Equal(t, []string{"grafana", "dingtalk"}, entry.Protocols, "注册表热生效")

	// update the protocol set (hot), then PUT without protocols keeps it
	w3, _ := tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/2",
		`{"name":"ops","protocols":["webhook","grafana"]}`)
	require.Equal(t, http.StatusOK, w3.Code)
	entry, _ = reg.FullEntry("tok-proto-b-0002")
	assert.Equal(t, []string{"webhook", "grafana"}, entry.Protocols)
	w4, _ := tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/2", `{"name":"ops"}`)
	require.Equal(t, http.StatusOK, w4.Code)
	entry, _ = reg.FullEntry("tok-proto-b-0002")
	assert.Equal(t, []string{"webhook", "grafana"}, entry.Protocols, "缺省 protocols = 保持原集合")

	// reveal: full token, only through the authed management surface
	w5, rev := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens/1/reveal", "")
	require.Equal(t, http.StatusOK, w5.Code)
	assert.Equal(t, "tok-proto-a-0001", rev["token"])
}

// #113: PUT distinguishes an omitted protocols key (keep stored) from an
// explicit empty array (narrow to nothing); there is no "empty = all" legacy
// default, so a cleared token is locked out of /hook until a protocol is
// re-enabled.
func TestIngestTokenProtocolsExplicitClear(t *testing.T) {
	mux, reg := tokensMux(t)
	_, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"lock","token":"tok-lock-0001","default_source":"mibee"}`)
	require.Equal(t, []any{"webhook"}, created["protocols"], "create default is explicit webhook only")

	w, _ := tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/1", `{"name":"lock","protocols":[]}`)
	require.Equal(t, http.StatusOK, w.Code)
	entry, ok := reg.FullEntry("tok-lock-0001")
	require.True(t, ok)
	assert.Empty(t, entry.Protocols, "explicit [] clears the set")

	// locked out on /hook
	ing := httptest.NewRequest(http.MethodPost, "/hook/tok-lock-0001", strings.NewReader(`{"title":"x"}`))
	iw := httptest.NewRecorder()
	mux.ServeHTTP(iw, ing)
	require.Equal(t, http.StatusForbidden, iw.Code)
	assert.Equal(t, "protocol_disabled", func() string {
		m := map[string]any{}
		_ = json.Unmarshal(iw.Body.Bytes(), &m)
		if e, ok := m["error"].(map[string]any); ok {
			s, _ := e["code"].(string)
			return s
		}
		return ""
	}())

	// omitting protocols keeps the (now empty) stored set — never widens
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/1", `{"name":"lock2"}`)
	require.Equal(t, http.StatusOK, w.Code)
	entry, _ = reg.FullEntry("tok-lock-0001")
	assert.Empty(t, entry.Protocols, "omitted protocols keep the stored set")

	// re-enable explicitly
	w, _ = tokensRequest(t, mux, http.MethodPut, "/api/v1/ingest-tokens/1",
		`{"name":"lock3","protocols":["webhook"]}`)
	require.Equal(t, http.StatusOK, w.Code)
	entry, _ = reg.FullEntry("tok-lock-0001")
	assert.Equal(t, []string{"webhook"}, entry.Protocols)
}
