package httpx

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 统一错误信封必须与 docs/api.md 约定一致：{"error":{"code":..,"message":..}}。
func TestErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	Error(rec, 400, "bad_request", "payload 缺少 title 字段")

	res := rec.Result()
	assert.Equal(t, "application/json", res.Header.Get("Content-Type"))
	assert.Equal(t, 400, res.StatusCode)

	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	assert.Equal(t, "bad_request", body.Error.Code)
	assert.Equal(t, "payload 缺少 title 字段", body.Error.Message)
}

func TestJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	JSON(rec, 200, map[string]any{"ok": true, "n": 3})

	res := rec.Result()
	assert.Equal(t, "application/json", res.Header.Get("Content-Type"))
	assert.Equal(t, 200, res.StatusCode)

	var body map[string]any
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	assert.Equal(t, true, body["ok"])
	assert.Equal(t, float64(3), body["n"])
}
