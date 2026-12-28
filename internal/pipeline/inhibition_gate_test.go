package pipeline

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #130: a trigger arms suppression for the same source; child symptoms are
// dropped + audited; recovery of the trigger releases the window; expiry
// bounds stale triggers.
func TestInhibitionGateArmSuppressRecoverExpire(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "inh.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	ctx := context.Background()

	ir := &store.InhibitionRule{
		Name:          "host down suppresses symptoms",
		SourceMatch:   rule.Match{Source: "host-agent"},
		TriggersOn:    rule.Match{Type: "host.down"},
		SuppressMatch: rule.Match{Type: "disk.full"},
		ExpiresAfterS: 60, Enabled: true,
	}
	require.NoError(t, db.InsertInhibitionRule(ctx, ir))

	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	g := newInhibitionGate(db, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })

	trigger := &bellapi.Event{ID: "e1", Source: "host-agent", Type: "host.down", Severity: "critical", Title: "down", DedupKey: "host-1"}
	d, err := g.Process(ctx, trigger, NewState(func() time.Time { return now }))
	require.NoError(t, err)
	assert.False(t, d.Drop, "the trigger event itself still notifies")

	// child symptom within expiry → suppressed + audited
	now = now.Add(10 * time.Second)
	child := &bellapi.Event{ID: "e2", Source: "host-agent", Type: "disk.full", Severity: "error", Title: "disk", DedupKey: "host-1-disk"}
	d, err = g.Process(ctx, child, NewState(func() time.Time { return now }))
	require.NoError(t, err)
	assert.True(t, d.Drop)
	assert.Contains(t, d.Reason, "host down suppresses symptoms")
	audit, err := db.ListInhibitionAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, "e2", audit[0].SuppressedEventID)

	// other source is unaffected
	other := &bellapi.Event{ID: "e3", Source: "other-host", Type: "disk.full", DedupKey: "x"}
	d, _ = g.Process(ctx, other, NewState(func() time.Time { return now }))
	assert.False(t, d.Drop)

	// recovery of the trigger (same source + dedup key) releases the window
	rec := &bellapi.Event{ID: "e4", Source: "host-agent", Type: "host.down", Severity: "info", Title: "up", DedupKey: "host-1"}
	rec.ResolvedAt = &now
	d, _ = g.Process(ctx, rec, NewState(func() time.Time { return now }))
	assert.False(t, d.Drop)
	child2 := &bellapi.Event{ID: "e5", Source: "host-agent", Type: "disk.full", Severity: "error", DedupKey: "host-1-disk2"}
	d, _ = g.Process(ctx, child2, NewState(func() time.Time { return now }))
	assert.False(t, d.Drop, "recovery clears inhibition")

	// re-arm then let it expire
	require.NoError(t, db.UpsertInhibitionState(ctx, store.InhibitionState{RuleID: ir.ID, Source: "host-agent", TriggerDedupKey: "host-1", ActivatedAt: now.UnixMilli(), ExpiresAt: now.Add(-time.Second).UnixMilli()}))
	child3 := &bellapi.Event{ID: "e6", Source: "host-agent", Type: "disk.full", DedupKey: "host-1-disk3"}
	d, _ = g.Process(ctx, child3, NewState(func() time.Time { return now }))
	assert.False(t, d.Drop, "expired inhibition no longer suppresses")
}
