package api

// 覆盖率提升批次 6（收尾）：抑制规则校验的匹配错误分支、联邦推送方法守卫、
// 万能导入的 apply 落库路径、ingest token 更新的 protocols/bot_secret 分支。

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

func TestValidateInhibitionMatchErrors(t *testing.T) {
	// expires 下界
	in := &store.InhibitionRule{Name: "x", ExpiresAfterS: -1,
		TriggersOn: rule.Match{Source: "nvr"}, SuppressMatch: rule.Match{Source: "nvr"}}
	assert.Contains(t, validateInhibition(in), "0..2592000")

	// expires 上界
	in.ExpiresAfterS = 31 * 24 * 3600
	assert.Contains(t, validateInhibition(in), "0..2592000")

	// 非法 severity_gte
	in.ExpiresAfterS = 0
	in.TriggersOn = rule.Match{Source: "nvr", SeverityGte: "zzz"}
	assert.Contains(t, validateInhibition(in), "severity_gte")

	// suppress_match 为空选择器
	in.TriggersOn = rule.Match{Source: "nvr"}
	in.SuppressMatch = rule.Match{}
	assert.Contains(t, validateInhibition(in), "suppress_match selector must not be empty")

	// source_match 非法表达式（可空，但非法 severity 同样校验）
	in.SuppressMatch = rule.Match{Source: "nvr"}
	in.SourceMatch = rule.Match{SeverityGte: "zzz"}
	assert.Contains(t, validateInhibition(in), "source_match:")
}

func TestFederationPushMethodGuard(t *testing.T) {
	_, mux, _ := newFedAPI(t, config.FederationAccept{Enabled: true,
		Token: "sekrit", AllowedOrigins: []string{"hq"}},
		nil, nil)

	// GET → 405（POST-only；accept 已启用所以能到方法分支）
	req := httptest.NewRequest(http.MethodGet, "/api/ingest/federation/silence", nil)
	req.Header.Set("Authorization", "Bearer sekrit")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestImportAnyApplyChannels(t *testing.T) {
	_, h, token := newTestAPI(t)

	// apply=1：channels 格式真实落库（bell://webhook 指向本地 httptest）
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	body := `bell://webhook?url=` + url.QueryEscape(srv.URL+"/hook")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/import?format=channels&apply=1", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Less(t, w.Code, 300, "合法 channels 导入应成功: %s", w.Body.String())

	// 渠道真的进了库
	w2, body2 := get(t, h, token, "/api/v1/channels")
	require.Equal(t, http.StatusOK, w2.Code)
	chs := body2["channels"].([]any)
	require.NotEmpty(t, chs, "apply 导入后应有渠道行")

	// GET → 405
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/import", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req2)
	assert.Equal(t, http.StatusMethodNotAllowed, w3.Code)
}

func TestIngestTokenUpdateProtocolsAndBotSecret(t *testing.T) {
	mux, _ := tokensMux(t)

	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"tokA"}`)
	require.Less(t, w.Code, 300)
	id, _ := created["id"].(float64)
	require.NotZero(t, id)
	path := "/api/v1/ingest-tokens/" + strconv.FormatInt(int64(id), 10)

	// 显式 protocols 集合 + bot_secret（更新路径写入）
	var wUp *httptest.ResponseRecorder
	wUp, _ = tokensRequest(t, mux, http.MethodPut, path,
		`{"name":"tokA","protocols":["webhook"],"bot_secret":"bs-secret"}`)
	require.Equal(t, http.StatusOK, wUp.Code)

	// 列表回读：bot_secret 在（HasBotSecret=true，值不回显）
	w2, listed := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	require.Equal(t, http.StatusOK, w2.Code)
	toks := listed["tokens"].([]any)
	require.NotEmpty(t, toks)
	row, _ := toks[0].(map[string]any)
	assert.Equal(t, true, row["has_bot_secret"], "bot_secret 已设置但绝不回显")

	// bot_secret 置空（全量 PUT 语义：缺省 = 清除）
	var w3 *httptest.ResponseRecorder
	w3, _ = tokensRequest(t, mux, http.MethodPut, path, `{"name":"tokA"}`)
	require.Equal(t, http.StatusOK, w3.Code)
	_, listed2 := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	toks2 := listed2["tokens"].([]any)
	row2, _ := toks2[0].(map[string]any)
	assert.Equal(t, false, row2["has_bot_secret"], "缺省 bot_secret 应清除")
}
