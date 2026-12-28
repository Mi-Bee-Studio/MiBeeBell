package store

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInhibitionAndMuteIntervalRepos(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	ir := &InhibitionRule{Name: "r1", SourceMatch: rule.Match{Source: "host"}, TriggersOn: rule.Match{Type: "down"}, SuppressMatch: rule.Match{Type: "disk"}, ExpiresAfterS: 60, Enabled: true}
	require.NoError(t, db.InsertInhibitionRule(ctx, ir))
	require.NotZero(t, ir.ID)
	got, err := db.GetInhibitionRule(ctx, ir.ID)
	require.NoError(t, err)
	assert.Equal(t, "r1", got.Name)
	list, err := db.ListInhibitionRules(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	ir.Name = "r1b"
	ir.Enabled = false
	require.NoError(t, db.UpdateInhibitionRule(ctx, ir))
	got, _ = db.GetInhibitionRule(ctx, ir.ID)
	assert.Equal(t, "r1b", got.Name)
	assert.False(t, got.Enabled)
	require.Error(t, db.UpdateInhibitionRule(ctx, &InhibitionRule{ID: 99999}))

	now := time.Now().UnixMilli()
	require.NoError(t, db.UpsertInhibitionState(ctx, InhibitionState{RuleID: ir.ID, Source: "host", TriggerDedupKey: "k1", ActivatedAt: now, ExpiresAt: now + 60000}))
	active, err := db.ActiveInhibition(ctx, ir.ID, "host", now)
	require.NoError(t, err)
	require.NotNil(t, active)
	assert.Equal(t, "k1", active.TriggerDedupKey)
	expired, err := db.ActiveInhibition(ctx, ir.ID, "host", now+120000)
	require.NoError(t, err)
	assert.Nil(t, expired)
	require.NoError(t, db.ClearInhibitionByTrigger(ctx, "host", "k1"))
	active, _ = db.ActiveInhibition(ctx, ir.ID, "host", now)
	assert.Nil(t, active)

	require.NoError(t, db.InsertInhibitionAudit(ctx, InhibitionAudit{RuleID: ir.ID, RuleName: "r1", Source: "host", TriggerDedupKey: "k1", SuppressedEventID: "e1", SuppressedDedupKey: "k2", Reason: "x"}))
	audit, err := db.ListInhibitionAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, "e1", audit[0].SuppressedEventID)

	// Delete cascades state; missing id → ErrNoRows
	require.NoError(t, db.UpsertInhibitionState(ctx, InhibitionState{RuleID: ir.ID, Source: "host", TriggerDedupKey: "k1", ActivatedAt: now, ExpiresAt: now + 1000}))
	require.NoError(t, db.DeleteInhibitionRule(ctx, ir.ID))
	st, _ := db.ActiveInhibition(ctx, ir.ID, "host", now)
	assert.Nil(t, st)
	require.Error(t, db.DeleteInhibitionRule(ctx, ir.ID))
	_, err = db.GetInhibitionRule(ctx, ir.ID)
	require.Error(t, err)

	// mute intervals
	iv := &MuteInterval{Name: "night", CronExpr: "23:00-06:00", Timezone: "UTC", Exceptions: []string{"2026-12-31"}}
	require.NoError(t, db.InsertMuteInterval(ctx, iv))
	require.NotZero(t, iv.ID)
	ivs, err := db.ListMuteIntervals(ctx)
	require.NoError(t, err)
	require.Len(t, ivs, 1)
	assert.Equal(t, []string{"2026-12-31"}, ivs[0].Exceptions)
	one, err := db.GetMuteInterval(ctx, iv.ID)
	require.NoError(t, err)
	assert.Equal(t, "night", one.Name)
	found, err := db.FindMuteIntervalByName(ctx, "night")
	require.NoError(t, err)
	require.NotNil(t, found)
	missing, err := db.FindMuteIntervalByName(ctx, "nope")
	require.NoError(t, err)
	assert.Nil(t, missing)
	iv.CronExpr = "22:00-07:00"
	require.NoError(t, db.UpdateMuteInterval(ctx, iv))
	one, _ = db.GetMuteInterval(ctx, iv.ID)
	assert.Equal(t, "22:00-07:00", one.CronExpr)
	require.NoError(t, db.DeleteMuteInterval(ctx, iv.ID))
	require.Error(t, db.DeleteMuteInterval(ctx, iv.ID))
	_, err = db.GetMuteInterval(ctx, iv.ID)
	require.Error(t, err)
	require.Error(t, db.UpdateMuteInterval(ctx, iv))
}
