package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClawSessionUpsertAndConsume(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	s := &ClawSession{AppID: "A1", OpenID: "U1", ContextToken: "T1", QuotaRemaining: 2}
	require.NoError(t, db.UpsertClawSession(ctx, s))

	tok, err := db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, "T1", tok)

	// a fresh inbound replaces the token and resets the quota
	require.NoError(t, db.UpsertClawSession(ctx, &ClawSession{
		AppID: "A1", OpenID: "U1", ContextToken: "T2", QuotaRemaining: 3}))
	tok, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, "T2", tok, "upsert overwrites the reply context")

	// burn the rest (quota 3 = three more successful consumes)
	_, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err)
	_, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err)
	_, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quota exhausted")
}

func TestClawSessionTTLWindow(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	old := time.Now().Add(-25 * time.Hour)
	require.NoError(t, db.UpsertClawSession(ctx, &ClawSession{
		AppID: "A1", OpenID: "U1", ContextToken: "T1", QuotaRemaining: 5, LastInboundAt: old}))

	_, err := db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reply window expired")
}

func TestClawSessionMissingRow(t *testing.T) {
	db := openTestDB(t)
	_, err := db.ConsumeClawSession(context.Background(), "ghost", "nobody", 24*time.Hour)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must message the bot first")
}

func TestClawSessionRefund(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.UpsertClawSession(ctx, &ClawSession{
		AppID: "A1", OpenID: "U1", ContextToken: "T1", QuotaRemaining: 1}))
	_, err := db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err)
	require.NoError(t, db.RefundClawSession(ctx, "A1", "U1"))
	_, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.NoError(t, err, "the refunded slot is spendable again")
}

func TestClawSessionPruneStale(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	old := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, db.UpsertClawSession(ctx, &ClawSession{
		AppID: "A1", OpenID: "U1", ContextToken: "T1", QuotaRemaining: 5, LastInboundAt: old}))

	n, err := db.DeleteStaleClawSessions(ctx, 7*24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	_, err = db.ConsumeClawSession(ctx, "A1", "U1", 24*time.Hour)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must message the bot first", "pruned row is gone")
}
