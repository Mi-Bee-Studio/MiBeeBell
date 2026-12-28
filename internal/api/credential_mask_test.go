package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	require.NoError(t, err)
	return string(b)
}

func decodeCfg(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(body, &m))
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(m["ConfigJSON"].(string)), &cfg))
	return cfg
}

// Every key encrypted at rest must also be masked on API reads.
func TestMaskConfigCoversAllSensitiveKeys(t *testing.T) {
	cfg := map[string]string{"note": "visible"}
	for _, k := range secret.SensitiveKeys {
		cfg[k] = "plain-secret-" + k
	}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var out map[string]string
	require.NoError(t, json.Unmarshal([]byte(maskConfig(string(raw))), &out))
	for _, k := range secret.SensitiveKeys {
		assert.Equal(t, maskSentinel, out[k], "key %s must be masked", k)
	}
	assert.Equal(t, "visible", out["note"])
}

func TestChannelWriteResponsesMaskCredentials(t *testing.T) {
	db, mux, token := newTestAPI(t)
	cfg := `{"to":"ops@example.test","user":"admin@example.test","devices":"cam1:dev-secret","accounts_json":"[{\"pass\":\"p1\"}]","secret":"tok123","note":"keep"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels", strings.NewReader(
		`{"Name":"smtp-pool","Type":"smtp","ConfigJSON":`+mustJSONString(t, cfg)+`}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created := decodeCfg(t, w.Body.Bytes())
	assert.Equal(t, maskSentinel, created["user"])
	assert.Equal(t, maskSentinel, created["devices"])
	assert.Equal(t, maskSentinel, created["accounts_json"])
	assert.Equal(t, maskSentinel, created["secret"])
	assert.Equal(t, "keep", created["note"])

	var createdMeta map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &createdMeta))
	id := int64(createdMeta["ID"].(float64))

	// PUT round-trip: masked values keep stored secrets and response stays masked
	putBody := `{"Name":"smtp-pool","Type":"smtp","ConfigJSON":` + mustJSONString(t,
		`{"to":"ops@example.test","user":"***","devices":"***","accounts_json":"***","secret":"***","note":"updated"}`) + `}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/channels/"+strconv.FormatInt(id, 10), strings.NewReader(putBody))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	putCfg := decodeCfg(t, w.Body.Bytes())
	assert.Equal(t, maskSentinel, putCfg["user"])
	assert.Equal(t, maskSentinel, putCfg["devices"])
	assert.Equal(t, maskSentinel, putCfg["accounts_json"])
	assert.Equal(t, "updated", putCfg["note"])

	// GET must be masked while DB kept the original secret
	_, got := get(t, mux, token, "/api/v1/channels")
	list := got["channels"].([]any)
	var gotCfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(list[0].(map[string]any)["ConfigJSON"].(string)), &gotCfg))
	assert.Equal(t, maskSentinel, gotCfg["accounts_json"])

	stored, err := db.GetChannel(t.Context(), id)
	require.NoError(t, err)
	assert.Contains(t, stored.ConfigJSON, "p1", "stored secret preserved on masked PUT")
	assert.Contains(t, stored.ConfigJSON, "dev-secret")
}

func TestIngestTokenBotSecretWriteOnly(t *testing.T) {
	mux, _ := tokensMux(t)
	w, created := tokensRequest(t, mux, http.MethodPost, "/api/v1/ingest-tokens",
		`{"name":"robot","bot_secret":"super-secret-sign"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	_, hasBotSecret := created["bot_secret"]
	assert.False(t, hasBotSecret, "bot_secret must never be echoed in create response")
	assert.Equal(t, true, created["has_bot_secret"])
	assert.NotContains(t, w.Body.String(), "super-secret-sign")

	_, listed := tokensRequest(t, mux, http.MethodGet, "/api/v1/ingest-tokens", "")
	items := listed["tokens"].([]any)
	row := items[0].(map[string]any)
	_, hasKey := row["bot_secret"]
	assert.False(t, hasKey, "list response must not include bot_secret key")
	raw, err := json.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "super-secret-sign")
}
