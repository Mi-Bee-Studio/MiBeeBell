package secret

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSensitiveNewCredentialKeys(t *testing.T) {
	c := mustCipher(t)
	in := `{"bot_token":"bt","auth_token":"at","access_key_secret":"aks","ilink_bot_id":"keep"}`
	out := c.EncryptConfig(in)

	var m map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &m))
	assert.Contains(t, m["bot_token"], Prefix)
	assert.Contains(t, m["auth_token"], Prefix)
	assert.Contains(t, m["access_key_secret"], Prefix)
	assert.Equal(t, "keep", m["ilink_bot_id"])

	dec, err := c.DecryptConfig(out)
	require.NoError(t, err)
	assert.JSONEq(t, in, dec)

	masked := MaskConfig(in)
	var mm map[string]string
	require.NoError(t, json.Unmarshal([]byte(masked), &mm))
	assert.Equal(t, MaskSentinel, mm["bot_token"])
	assert.Equal(t, MaskSentinel, mm["auth_token"])
	assert.Equal(t, MaskSentinel, mm["access_key_secret"])
	assert.Equal(t, "keep", mm["ilink_bot_id"])
}
