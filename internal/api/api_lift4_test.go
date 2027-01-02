package api

// 覆盖率提升批次 4：规则导出 yaml 面、导入守卫、setup 状态 API 全分支、
// setup 诊断三路（参数缺失/outcome 命中/存储回退）、导入端点方法守卫。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func TestRulesExportFormats(t *testing.T) {
	_, h, token := newTestAPI(t)

	// 默认 JSON bundle
	w, _ := get(t, h, token, "/api/v1/rules/export")
	require.Equal(t, http.StatusOK, w.Code)

	// yaml 格式：内容类型 + 可解析体
	w2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/rules/export?format=yaml", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Contains(t, w2.Header().Get("Content-Type"), "yaml")

	// 非 GET → 405
	req = httptest.NewRequest(http.MethodPost, "/api/v1/rules/export", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w3.Code)
}

func TestRulesImportGuards(t *testing.T) {
	_, h, token := newTestAPI(t)

	// GET → 405（import 是 POST-only）
	w, _ := get(t, h, token, "/api/v1/rules/import")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 无法解析的 body → 400
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rules/import", strings.NewReader("~~~"))
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusBadRequest, w2.Code)
	assert.Contains(t, w2.Body.String(), "bad_json")
}

func TestSetupStatusAPIStates(t *testing.T) {
	_, h, token := newTestAPI(t)

	// GET 初始状态
	w, body := get(t, h, token, "/api/v1/setup/status")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, body, "wizard_completed")
	assert.Equal(t, false, body["wizard_completed"])

	// POST completed=true
	req := httptest.NewRequest(http.MethodPost, "/api/v1/setup/status", strings.NewReader(`{"completed":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	var after map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &after))
	assert.Equal(t, true, after["wizard_completed"])

	// PUT dismissed=true
	req = httptest.NewRequest(http.MethodPut, "/api/v1/setup/status", strings.NewReader(`{"dismissed":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	require.Equal(t, http.StatusOK, w3.Code)

	// reset 清双 meta
	req = httptest.NewRequest(http.MethodPost, "/api/v1/setup/status", strings.NewReader(`{"reset":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	require.Equal(t, http.StatusOK, w4.Code)
	var afterReset map[string]any
	require.NoError(t, json.Unmarshal(w4.Body.Bytes(), &afterReset))
	assert.Equal(t, false, afterReset["wizard_completed"])

	// 坏 JSON → 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/setup/status", strings.NewReader("{x"))
	req.Header.Set("Authorization", "Bearer "+token)
	w5 := httptest.NewRecorder()
	h.ServeHTTP(w5, req)
	assert.Equal(t, http.StatusBadRequest, w5.Code)

	// DELETE → 405
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/setup/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w6 := httptest.NewRecorder()
	h.ServeHTTP(w6, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w6.Code)
}

func TestSetupDiagnosePaths(t *testing.T) {
	db, h, token := newTestAPI(t)

	// 缺参数 → 400
	w, _ := get(t, h, token, "/api/v1/setup/diagnose")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "missing")

	// 非 GET → 405
	req := httptest.NewRequest(http.MethodPost, "/api/v1/setup/diagnose?source_ref=x", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w2.Code)

	// outcomesFn 命中 → found:true（内存环优先；直调绕过 authed 包装）
	hooked := New(Config{DB: db, Hub: NewHub(8),
		Outcomes: func() []pipeline.Outcome {
			return []pipeline.Outcome{{
				EventID: "ev-hook", Source: "nvr", SourceRef: "cam-hook",
				Type: "motion", Title: "hook-hit", Outcome: "notified",
			}}
		}})
	wH := httptest.NewRecorder()
	hooked.setupDiagnose(wH, httptest.NewRequest(http.MethodGet, "/api/v1/setup/diagnose?source_ref=cam-hook", nil))
	require.Equal(t, http.StatusOK, wH.Code)
	assert.Contains(t, wH.Body.String(), "hook-hit", "内存 verdict 命中应原样返回")

	// 存储回退：outcome 环为空，但 db 里有带 SourceRef 的事件
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "nvr", Type: "motion",
		Severity: bellapi.SeverityWarning, Title: "mv", DedupKey: "d1",
		FiredAt: time.Now(), SourceRef: "cam-7",
	}))
	w3, body3 := get(t, h, token, "/api/v1/setup/diagnose?source_ref=cam-7")
	require.Equal(t, http.StatusOK, w3.Code)
	assert.Equal(t, true, body3["found"])
	assert.Contains(t, w3.Body.String(), "stored", "无内存 verdict 时给 stored 回退答案")
}
