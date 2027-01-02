package api

// 覆盖率提升批次 8（最终收尾二）：万能导入 rules 应用路径、
// ingest token 更新的排程字段与坏心跳校验分支。

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

func TestImportAnyApplyRules(t *testing.T) {
	db, h, token := newTestAPI(t)
	createChannelRow(t, db, "imp-ch", "gotify", store.ChannelModeBroadcast, `{}`)

	// apply=1：rules 格式经 applyRuleBundle 真实落库（引用已存在渠道）
	bundle := `[{"Name":"lift-rule-1","Match":{"source":"nvr"},"Channels":["imp-ch"]}]`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/import?format=rules&apply=1",
		strings.NewReader(bundle))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Less(t, w.Code, 300, "rules 导入应成功: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "rules_report")

	// 落库验证：规则列表出现同名规则
	w2, body := get(t, h, token, "/api/v1/rules")
	require.Equal(t, http.StatusOK, w2.Code)
	rules, _ := body["rules"].([]any)
	require.NotEmpty(t, rules, "apply 导入后规则列表应有行")
	found := false
	for _, r := range rules {
		if m, ok := r.(map[string]any); ok && m["Name"] == "lift-rule-1" {
			found = true
		}
	}
	assert.True(t, found, "导入的规则应出现在列表中")

	// 未知格式 → 400 bad_import
	req = httptest.NewRequest(http.MethodPost, "/api/v1/import?format=xml",
		strings.NewReader("<x/>"))
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Contains(t, w3.Body.String(), "bad_import")

	// dry-run rules：预览报告不改库
	req = httptest.NewRequest(http.MethodPost, "/api/v1/import?format=rules",
		strings.NewReader(`[{"Name":"lift-rule-2","Match":{"source":"nvr"},"Channels":["imp-ch"]}]`))
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	require.Less(t, w4.Code, 300)
	assert.Contains(t, w4.Body.String(), `"dry_run":true`)
}

func TestIngestTokenUpdateScheduleFields(t *testing.T) {
	mux, _ := tokensMux(t)

	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens", `{"name":"tokHB"}`)
	require.Less(t, w.Code, 300)
	id, _ := created["id"].(float64)
	require.NotZero(t, id)
	path := "/api/v1/ingest-tokens/" + strconv.FormatInt(int64(id), 10)

	// 非法心跳超时（负值）→ 400 bad_heartbeat
	w2, _ := tokensRequest(t, mux, http.MethodPut, path,
		`{"name":"tokHB","heartbeat_timeout_s":-5}`)
	assert.Equal(t, http.StatusBadRequest, w2.Code)
	assert.Contains(t, w2.Body.String(), "bad_heartbeat")

	// 非法时区 → 400 bad_heartbeat（errBadTimezone 走同一信封）
	w3, _ := tokensRequest(t, mux, http.MethodPut, path,
		`{"name":"tokHB","heartbeat_timezone":"Mars/Olympus"}`)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Contains(t, w3.Body.String(), "bad_heartbeat")

	// 合法排程全集 → 200 saved
	w4, _ := tokensRequest(t, mux, http.MethodPut, path, `{"name":"tokHB",
		"heartbeat_timeout_s":300,"heartbeat_schedule":"* * * * *","heartbeat_timezone":"Asia/Shanghai",
		"heartbeat_grace_s":60,"heartbeat_missed_n":3,"heartbeat_source_ref":"cam-1"}`)
	require.Equal(t, http.StatusOK, w4.Code)

	// 回读验证排程字段已驻留
	w5, listed := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	require.Equal(t, http.StatusOK, w5.Code)
	toks := listed["tokens"].([]any)
	require.NotEmpty(t, toks)
	row, _ := toks[0].(map[string]any)
	hb, _ := row["heartbeat"].(map[string]any)
	require.NotNil(t, hb)
	assert.Equal(t, float64(300), hb["timeout_s"])
	assert.Equal(t, "* * * * *", hb["schedule"])
	assert.Equal(t, "cam-1", hb["expected_source_ref"])
}
