package secret

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// IsSensitive / IsEnc 的判定矩阵（API 遮罩与解密路由共用这两把尺子）。
func TestIsSensitiveAndIsEncMatrix(t *testing.T) {
	for _, k := range SensitiveKeys {
		assert.True(t, IsSensitive(k), k)
	}
	assert.False(t, IsSensitive("topic"))
	assert.False(t, IsSensitive("ilink_bot_id"))
	assert.False(t, IsSensitive(""))

	c := mustCipher(t)
	enc := c.Encrypt("v")
	assert.True(t, IsEnc(enc), "enc: 前缀即密文")
	assert.False(t, IsEnc("plaintext"))
	assert.False(t, IsEnc("enc:"), "只有前缀没有内容不算密文")
	assert.False(t, IsEnc(""))
}

// NewKey：32 字节、两次取样不重复（随机源活跃）。
func TestNewKeyLengthAndRandomness(t *testing.T) {
	k1, k2 := NewKey(), NewKey()
	require.Len(t, k1, 32)
	require.Len(t, k2, 32)
	assert.NotEqual(t, k1, k2, "两次取样不得相同")
}

// New：非 32 字节钥匙报错；32 字节构建成功且能往返。
func TestNewRejectsWrongLengths(t *testing.T) {
	for _, n := range []int{0, 1, 16, 31, 33, 64} {
		_, err := New(make([]byte, n))
		require.Error(t, err, "len=%d", n)
		assert.Contains(t, err.Error(), "32 bytes")
	}
	c, err := New(NewKey())
	require.NoError(t, err)
	assert.Equal(t, "v", mustDecrypt(t, c, c.Encrypt("v")))
}

// MaskConfig：非 JSON 原样透传；空对象不炸；非敏感键保持原值。
func TestMaskConfigPassthroughMatrix(t *testing.T) {
	assert.Equal(t, "not-json", MaskConfig("not-json"))
	assert.Equal(t, "", MaskConfig(""))
	assert.Equal(t, "null", MaskConfig("null"), "null 解不出 map：透传")

	out := MaskConfig(`{"topic":"ops","token":"tk"}`)
	assert.Contains(t, out, MaskSentinel)
	assert.Contains(t, out, `"topic":"ops"`)
}

// EncryptConfig/DecryptConfig 幂等之外：值原样是明文时 DecryptConfig 返回
// 输入原文（不改写顺序、不重排键序的副作用最小化）。
func TestDecryptConfigPassthroughWithoutEncValues(t *testing.T) {
	c := mustCipher(t)
	in := `{"topic":"ops","password":"plain-but-not-enc"}`
	out, err := c.DecryptConfig(in)
	require.NoError(t, err)
	assert.Equal(t, in, out, "无 enc: 值时原样返回")
}

// ResolveEnc：明文原样过；密文配钥匙解开；密文无钥匙报错（绝不当明文用）；
// 解不开报错并带字段名。
func TestResolveEncMatrix(t *testing.T) {
	c := mustCipher(t)
	sealed := c.Encrypt("s3cret")

	got, err := ResolveEnc("plain", "mqtt password", c)
	require.NoError(t, err)
	assert.Equal(t, "plain", got)

	got, err = ResolveEnc(sealed, "mqtt password", c)
	require.NoError(t, err)
	assert.Equal(t, "s3cret", got)

	got, err = ResolveEnc("plain", "mqtt password", nil)
	require.NoError(t, err)
	assert.Equal(t, "plain", got, "明文不需要钥匙")

	_, err = ResolveEnc(sealed, "mqtt password", nil)
	require.Error(t, err, "密文无钥匙必须报错")
	assert.Contains(t, err.Error(), "crypto.key is not configured")

	other, err := New(NewKey())
	require.NoError(t, err)
	_, err = ResolveEnc(sealed, "ingest.email.password", other)
	require.Error(t, err, "错钥匙解不开")
	assert.Contains(t, err.Error(), "ingest.email.password")
}

// DecryptConfig：错钥匙解 enc 值时带字段名上抛（配置里坏的是哪个凭据一目了然）。
func TestDecryptConfigWrongKeyNamesField(t *testing.T) {
	writer := mustCipher(t)
	reader, err := New(NewKey())
	require.NoError(t, err)
	sealed := writer.EncryptConfig(`{"token":"tk","topic":"ops"}`)

	_, err = reader.DecryptConfig(sealed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"token"`)
}

// mustDecrypt 是本文件的小助手：解密失败即测试失败。
func mustDecrypt(t *testing.T, c *Cipher, v string) string {
	t.Helper()
	got, err := c.Decrypt(v)
	require.NoError(t, err)
	return got
}

// FromBase64 对合法 32 字节 base64 的往返（补齐既有测试未覆盖的构造路径）。
func TestFromBase64Roundtrip(t *testing.T) {
	key := NewKey()
	c, err := FromBase64(base64.StdEncoding.EncodeToString(key))
	require.NoError(t, err)
	assert.Equal(t, "x", mustDecrypt(t, c, c.Encrypt("x")))
}
