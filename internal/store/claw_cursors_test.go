package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClawCursorRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	got, err := db.GetClawCursor(ctx, "bot-a")
	require.NoError(t, err)
	assert.Equal(t, "", got, "unknown bot starts with an empty cursor")

	require.NoError(t, db.SetClawCursor(ctx, "bot-a", "cursor-1"))
	got, err = db.GetClawCursor(ctx, "bot-a")
	require.NoError(t, err)
	assert.Equal(t, "cursor-1", got)

	// upsert replaces the previous cursor for the same bot only
	require.NoError(t, db.SetClawCursor(ctx, "bot-a", "cursor-2"))
	require.NoError(t, db.SetClawCursor(ctx, "bot-b", "other"))
	got, err = db.GetClawCursor(ctx, "bot-a")
	require.NoError(t, err)
	assert.Equal(t, "cursor-2", got)
	got, err = db.GetClawCursor(ctx, "bot-b")
	require.NoError(t, err)
	assert.Equal(t, "other", got)

	require.Error(t, db.SetClawCursor(ctx, "", "x"), "empty bot id is rejected")
}
