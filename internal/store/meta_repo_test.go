package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 010: instance metadata kv round-trip (backs the stable device_id
// the discovery layer exposes).
func TestMetaRoundTrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// missing key: not an error
	v, ok, err := db.GetMeta(ctx, "device_id")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, v)

	// insert → read back
	require.NoError(t, db.SetMeta(ctx, "device_id", "01936a1e-0000-7000-8000-000000000001"))
	v, ok, err = db.GetMeta(ctx, "device_id")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "01936a1e-0000-7000-8000-000000000001", v)

	// upsert overwrites; unrelated keys coexist
	require.NoError(t, db.SetMeta(ctx, "device_id", "replacement"))
	require.NoError(t, db.SetMeta(ctx, "other", "x"))
	v, _, err = db.GetMeta(ctx, "device_id")
	require.NoError(t, err)
	assert.Equal(t, "replacement", v)
	v, ok, err = db.GetMeta(ctx, "other")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "x", v)
}
