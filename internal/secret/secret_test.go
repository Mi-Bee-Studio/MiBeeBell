package secret

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := New(NewKey())
	require.NoError(t, err)
	return c
}

func TestRoundtrip(t *testing.T) {
	c := mustCipher(t)
	sealed := c.Encrypt("wecom-key-42")
	assert.Contains(t, sealed, Prefix)
	plain, err := c.Decrypt(sealed)
	require.NoError(t, err)
	assert.Equal(t, "wecom-key-42", plain)
}

func TestEncryptIsNonDeterministic(t *testing.T) {
	c := mustCipher(t)
	assert.NotEqual(t, c.Encrypt("x"), c.Encrypt("x"), "fresh nonce per call")
}

func TestDecryptPassthroughPlaintext(t *testing.T) {
	c := mustCipher(t)
	plain, err := c.Decrypt("not-encrypted")
	require.NoError(t, err)
	assert.Equal(t, "not-encrypted", plain)
}

func TestWrongKeyFailsWithHint(t *testing.T) {
	sealed := mustCipher(t).Encrypt("s3cret")
	other := mustCipher(t)
	_, err := other.Decrypt(sealed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "crypto.key")
}

func TestShortAndMalformedEncValues(t *testing.T) {
	c := mustCipher(t)
	for _, v := range []string{"enc:", "enc:!!!", "enc:QQ=="} {
		_, err := c.Decrypt(v)
		require.Error(t, err, "value %q must not decrypt", v)
	}
}

func TestNewRejectsBadKeyLength(t *testing.T) {
	_, err := New([]byte("short"))
	require.Error(t, err)
}

func TestFromBase64(t *testing.T) {
	_, err := FromBase64("aGVsbG8=") // 5 bytes, not 32
	require.ErrorContains(t, err, "32 bytes")

	_, err = FromBase64("!!!")
	require.ErrorContains(t, err, "base64")

	key := NewKey()
	_, err = FromBase64(enc(key))
	require.NoError(t, err)
}

func enc(b []byte) string {
	return b64Std(b)
}

func TestEncryptConfigOnlySensitiveKeys(t *testing.T) {
	c := mustCipher(t)
	in := `{"token":"t1","key":"k1","user":"u1","chat_id":"42","proxy":"socks5://h:1","secret":"","url":"http://x","devices":"dev-a:tok-a;dev-b:tok-b"}`
	out := c.EncryptConfig(in)

	var m map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &m))
	assert.Contains(t, m["token"], Prefix)
	assert.Contains(t, m["key"], Prefix)
	assert.Contains(t, m["user"], Prefix, "pushover user key is credential-ish too")
	assert.Contains(t, m["url"], Prefix)
	assert.Contains(t, m["devices"], Prefix, "scout device credentials must be encrypted at rest")
	assert.Equal(t, "42", m["chat_id"])
	assert.Equal(t, "socks5://h:1", m["proxy"])
	assert.Equal(t, "", m["secret"], "empty values stay empty, no enc: of nothing")

	dec, err := c.DecryptConfig(out)
	require.NoError(t, err)
	assert.JSONEq(t, in, dec)
}

func TestEncryptConfigIdempotent(t *testing.T) {
	c := mustCipher(t)
	once := c.EncryptConfig(`{"token":"t1","chat_id":"9"}`)
	twice := c.EncryptConfig(once)
	assert.Equal(t, once, twice, "re-encrypting encrypted values is a no-op")
}

func TestEncryptConfigUnparsablePassthrough(t *testing.T) {
	c := mustCipher(t)
	assert.Equal(t, "not json", c.EncryptConfig("not json"))
	dec, err := c.DecryptConfig("not json")
	require.NoError(t, err)
	assert.Equal(t, "not json", dec)
}

func TestDecryptConfigKeepsPlaintextBlobUntouched(t *testing.T) {
	c := mustCipher(t)
	in := `{"chat_id":"9"}`
	out, err := c.DecryptConfig(in)
	require.NoError(t, err)
	assert.Equal(t, in, out, "no enc: values → byte-identical return")
}

func TestDecryptAnyKeyName(t *testing.T) {
	c := mustCipher(t)
	// manually encrypted non-sensitive key still decrypts (prefix-driven)
	blob := `{"custom_field":"` + c.Encrypt("v") + `"}`
	out, err := c.DecryptConfig(blob)
	require.NoError(t, err)
	assert.JSONEq(t, `{"custom_field":"v"}`, out)
}
