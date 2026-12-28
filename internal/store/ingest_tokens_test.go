package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 004: ingest token CRUD round-trip + uniqueness.
func TestIngestTokensCRUD(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	a := &IngestToken{Name: "steward", Token: "tok-a-123456", DefaultSource: "mibee-steward"}
	require.NoError(t, db.InsertIngestToken(ctx, a))
	require.NotZero(t, a.ID)
	assert.False(t, a.CreatedAt.IsZero())

	// duplicate token value → conflict
	dup := &IngestToken{Name: "x", Token: "tok-a-123456", DefaultSource: ""}
	err := db.InsertIngestToken(ctx, dup)
	require.Error(t, err, "token 值唯一")

	b := &IngestToken{Name: "nvr", Token: "tok-b-654321", DefaultSource: "mibee-nvr"}
	require.NoError(t, db.InsertIngestToken(ctx, b))

	rows, err := db.ListIngestTokens(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "tok-a-123456", rows[0].Token)

	// update metadata (token immutable by design)
	require.NoError(t, db.UpdateIngestToken(ctx, a.ID, "steward-prod", "mibee-steward", "", []string{"webhook"}, HeartbeatConfig{TimeoutS: 0}))
	got, err := db.GetIngestToken(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "steward-prod", got.Name)
	assert.Equal(t, "mibee-steward", got.DefaultSource)

	// delete + not-found paths
	require.NoError(t, db.DeleteIngestToken(ctx, b.ID))
	require.Error(t, db.DeleteIngestToken(ctx, b.ID), "二次删除报 not found")
	_, err = db.GetIngestToken(ctx, b.ID)
	require.Error(t, err)
	require.Error(t, db.UpdateIngestToken(ctx, b.ID, "x", "y", "", nil, HeartbeatConfig{}))
}
