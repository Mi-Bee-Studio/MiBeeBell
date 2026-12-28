package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 005 + heartbeat repo: monitored-token state machine
// (touch → ok; watchdog marks alerted; recovery touch returns recovered).
func TestHeartbeatRoundTrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	mon := &IngestToken{Name: "nvr", Token: "tok-hb-111111", DefaultSource: "mibee-nvr", HeartbeatTimeoutS: 300}
	off := &IngestToken{Name: "misc", Token: "tok-hb-222222", DefaultSource: "misc"}
	require.NoError(t, db.InsertIngestToken(ctx, mon))
	require.NoError(t, db.InsertIngestToken(ctx, off))

	// only tokens with a timeout are monitored; a token that never beat
	// still shows up (state ok, last_beat 0 — watchdog treats "no
	// baseline yet" as not alertable)
	watched, err := db.ListHeartbeatMonitored(ctx)
	require.NoError(t, err)
	require.Len(t, watched, 1)
	assert.Equal(t, mon.ID, watched[0].TokenID)
	assert.Equal(t, "mibee-nvr", watched[0].Source)
	assert.Equal(t, int64(0), watched[0].LastBeatMS)
	assert.Equal(t, HeartbeatOK, watched[0].State)

	// first beat: no recovery (was never alerted)
	rec, err := db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	assert.False(t, rec)

	watched, err = db.ListHeartbeatMonitored(ctx)
	require.NoError(t, err)
	assert.NotZero(t, watched[0].LastBeatMS, "首次心跳落库")

	// watchdog marks alerted, then the next beat recovers
	require.NoError(t, db.SetHeartbeatState(ctx, mon.ID, HeartbeatAlerted))
	rec, err = db.TouchHeartbeat(ctx, mon.ID)
	require.NoError(t, err)
	assert.True(t, rec, "告警后心跳 → 恢复")

	watched, err = db.ListHeartbeatMonitored(ctx)
	require.NoError(t, err)
	assert.Equal(t, HeartbeatOK, watched[0].State)

	// delete cascades the state row (no zombie heartbeats)
	require.NoError(t, db.DeleteIngestToken(ctx, mon.ID))
	watched, err = db.ListHeartbeatMonitored(ctx)
	require.NoError(t, err)
	assert.Empty(t, watched)
}

// The timeout column round-trips through insert/update/list/get.
func TestIngestTokenHeartbeatField(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	tok := &IngestToken{Name: "n", Token: "tok-hbf-333333", DefaultSource: "s", HeartbeatTimeoutS: 600}
	require.NoError(t, db.InsertIngestToken(ctx, tok))

	got, err := db.GetIngestToken(ctx, tok.ID)
	require.NoError(t, err)
	assert.Equal(t, 600, got.HeartbeatTimeoutS)

	require.NoError(t, db.UpdateIngestToken(ctx, tok.ID, "n2", "s2", "", nil, HeartbeatConfig{}))
	got, err = db.GetIngestToken(ctx, tok.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, got.HeartbeatTimeoutS, "超时可清零（停监护）")
}
