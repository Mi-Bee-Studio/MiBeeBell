package store

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawChannelConfig reads config_json straight from SQL, bypassing any
// decrypt-on-read, so tests can assert what is actually at rest.
func rawChannelConfig(t *testing.T, db *DB, id int64) map[string]string {
	t.Helper()
	var raw string
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT config_json FROM channels WHERE id = ?`, id).Scan(&raw))
	var m map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &m))
	return m
}

func cipher(t *testing.T) *secret.Cipher {
	t.Helper()
	c, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	return c
}

func TestChannelCryptoRoundtrip(t *testing.T) {
	db := openTestDB(t)
	db.SetCrypto(cipher(t))
	ctx := context.Background()

	c := &Channel{Name: "tg", Type: "telegram",
		ConfigJSON: `{"token":"abc123","chat_id":"42","proxy":"socks5://127.0.0.1:1080"}`,
		Enabled:    true}
	require.NoError(t, db.InsertChannel(ctx, c))

	atRest := rawChannelConfig(t, db, c.ID)
	assert.NotEqual(t, "abc123", atRest["token"], "token must be encrypted at rest")
	assert.Contains(t, atRest["token"], "enc:", "encrypted values carry the enc: prefix")
	assert.Equal(t, "42", atRest["chat_id"], "chat_id is not a credential")
	assert.Equal(t, "socks5://127.0.0.1:1080", atRest["proxy"], "proxy is not a credential")

	got, err := db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "abc123", jsonGet(t, got[0].ConfigJSON, "token"), "reads return plaintext to the caller")

	enabled, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	require.Len(t, enabled, 1)
	assert.Equal(t, "abc123", jsonGet(t, enabled[0].ConfigJSON, "token"))
}

func jsonGet(t *testing.T, cfgJSON, key string) string {
	t.Helper()
	var m map[string]string
	require.NoError(t, json.Unmarshal([]byte(cfgJSON), &m))
	return m[key]
}

func TestChannelCryptoUpdateRewrites(t *testing.T) {
	db := openTestDB(t)
	db.SetCrypto(cipher(t))
	ctx := context.Background()

	c := &Channel{Name: "w", Type: "wecom_robot", ConfigJSON: `{"key":"k1"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c))
	first := rawChannelConfig(t, db, c.ID)["key"]

	c.ConfigJSON = `{"key":"k2"}`
	require.NoError(t, db.UpdateChannel(ctx, c))
	second := rawChannelConfig(t, db, c.ID)["key"]
	assert.NotEqual(t, first, second, "update re-encrypts with a fresh nonce")

	got, err := db.ListChannels(ctx)
	require.NoError(t, err)
	assert.Equal(t, "k2", jsonGet(t, got[0].ConfigJSON, "key"))
}

func TestChannelCryptoWrongKeyFailsLoud(t *testing.T) {
	db := openTestDB(t)
	db.SetCrypto(cipher(t))
	ctx := context.Background()

	c := &Channel{Name: "w", Type: "wecom_robot", ConfigJSON: `{"key":"k1"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c))

	other, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	db.SetCrypto(other)

	_, err = db.ListChannels(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "crypto.key", "error must point at the key, not GCM internals")

	_, err = db.ListEnabledChannels(ctx)
	require.Error(t, err)
}

func TestChannelCryptoNilCipherPassthrough(t *testing.T) {
	db := openTestDB(t) // no SetCrypto
	ctx := context.Background()

	c := &Channel{Name: "w", Type: "webhook", ConfigJSON: `{"url":"http://x"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c))
	assert.Equal(t, "http://x", rawChannelConfig(t, db, c.ID)["url"], "no cipher = plaintext passthrough")

	got, err := db.ListChannels(ctx)
	require.NoError(t, err)
	assert.Equal(t, "http://x", jsonGet(t, got[0].ConfigJSON, "url"))
}

func TestEncryptChannelSecretsMigration(t *testing.T) {
	db := openTestDB(t) // write plaintext first
	ctx := context.Background()

	c := &Channel{Name: "w", Type: "webhook",
		ConfigJSON: `{"url":"http://x","token":"t1","chat_id":"9"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c))
	c2 := &Channel{Name: "w2", Type: "webhook", ConfigJSON: `{"url":"http://y"}`, Enabled: true}
	require.NoError(t, db.InsertChannel(ctx, c2))

	db.SetCrypto(cipher(t))
	channels, fields, err := db.EncryptChannelSecrets(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, channels)
	assert.Equal(t, 3, fields, "url+token on w, url on w2")

	assert.Contains(t, rawChannelConfig(t, db, c.ID)["token"], "enc:")
	assert.Equal(t, "9", rawChannelConfig(t, db, c.ID)["chat_id"])

	// idempotent: a second pass changes nothing
	channels, fields, err = db.EncryptChannelSecrets(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, channels)
	assert.Equal(t, 0, fields)
}
