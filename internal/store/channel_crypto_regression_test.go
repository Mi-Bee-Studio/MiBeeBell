package store

import (
	"context"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetChannelDecryptsCredentials(t *testing.T) {
	db := openTestDB(t)
	cipher, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	db.SetCrypto(cipher)
	ctx := context.Background()

	require.NoError(t, db.InsertChannel(ctx, &Channel{
		Name: "enc-ch", Type: "clawbot", Enabled: true,
		ConfigJSON: `{"bot_token":"secret-tok","openid":"U1"}`,
	}))
	rows, err := db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	// at rest the token is ciphertext
	var raw string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT config_json FROM channels WHERE id = ?", rows[0].ID).Scan(&raw))
	assert.NotContains(t, raw, "secret-tok")
	assert.Contains(t, raw, secret.Prefix)

	// GetChannel returns decrypted JSON (regression: slice copy dropped the result)
	got, err := db.GetChannel(ctx, rows[0].ID)
	require.NoError(t, err)
	assert.Contains(t, got.ConfigJSON, "secret-tok")
	assert.NotContains(t, got.ConfigJSON, secret.Prefix)
}
