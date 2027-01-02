package api

// 覆盖率提升批次 5（收尾）：sortedCounts 排序语义、unwrapNoRows、maskToken
// 边界、overview 参数校验、retention/render 校验错误、订阅 unwrapNoRows。

import (
	"database/sql"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSortedCountsOrdering(t *testing.T) {
	got := sortedCounts(map[string]int{"b": 2, "a": 2, "c": 5, "d": 1})
	require.Len(t, got, 4)
	// 计数降序、同计数按名字典序
	assert.Equal(t, "c", got[0].Rule)
	assert.Equal(t, "a", got[1].Rule)
	assert.Equal(t, "b", got[2].Rule)
	assert.Equal(t, "d", got[3].Rule)

	assert.Empty(t, sortedCounts(nil))
}

func TestUnwrapNoRows(t *testing.T) {
	assert.Equal(t, sql.ErrNoRows, unwrapNoRows(sql.ErrNoRows))
	custom := errors.New("boom")
	assert.Equal(t, custom, unwrapNoRows(custom))
}

func TestMaskTokenBounds(t *testing.T) {
	assert.Equal(t, "***", maskToken(""))
	assert.Equal(t, "***", maskToken("abc"))
	assert.Equal(t, "***", maskToken("abcd"))
	assert.Equal(t, "***wxyz", maskToken("abcdefghwxyz"))
}

func TestOverviewParamGuard(t *testing.T) {
	_, h, token := newTestAPI(t)

	// 非法 day_start_ms → 400
	w, _ := get(t, h, token, "/api/v1/overview?day_start_ms=abc")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "param")

	w, _ = get(t, h, token, "/api/v1/overview?day_start_ms=-5")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 合法值 + 缺省
	w2, _ := get(t, h, token, "/api/v1/overview?day_start_ms=1767000000000")
	require.Equal(t, http.StatusOK, w2.Code)
	w3, _ := get(t, h, token, "/api/v1/overview")
	require.Equal(t, http.StatusOK, w3.Code)
}

func TestSettingsRetentionRenderValidationErrors(t *testing.T) {
	mux, token, _ := newSettingsAPI(t)

	// retention：非法时长字符串 → 400
	w, _ := sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/retention",
		`{"events":"not-a-duration"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid")

	// render：非法语言 → 400
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/render",
		`{"default_lang":"fr-FR","timezone":"Asia/Shanghai"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid")

	// render：合法默认语言落盘
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/render",
		`{"default_lang":"en-US","timezone":"Asia/Shanghai"}`)
	require.Equal(t, http.StatusOK, w.Code)

	// retention：合法值落盘并回读
	w, _ = sectionReq(t, mux, token, http.MethodPut, "/api/v1/settings/retention",
		`{"events":"45d","notifications":"120d","deliveries":"45d","stale_sources":"7d"}`)
	require.Equal(t, http.StatusOK, w.Code)
	w2, body := sectionReq(t, mux, token, http.MethodGet, "/api/v1/settings/retention", "")
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, "45d", body["events"])
}
