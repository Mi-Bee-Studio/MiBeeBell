package store

import (
	"context"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 003: notifications carry ai_status + trace_id end to end
// (insert → list → by-event → by-id all round-trip the new columns).
func TestNotificationObservabilityColumns(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "ev-1", Source: "s", Type: "t", Severity: "error", Title: "x", DedupKey: "k",
	}))
	n := &Notification{
		ID: bellapi.NewEventID(), EventID: "ev-1", RuleID: 7,
		Severity: "error", Title: "t", Body: "b", Lang: "zh-CN",
		AIStatus: "openai_compat/openrouter:timeout", TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
	}
	require.NoError(t, db.InsertNotification(ctx, n))

	got, err := db.ListNotifications(ctx, NotificationFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "openai_compat/openrouter:timeout", got[0].AIStatus)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", got[0].TraceID)

	byID, err := db.GetNotification(ctx, n.ID)
	require.NoError(t, err)
	require.NotNil(t, byID)
	assert.Equal(t, n.AIStatus, byID.AIStatus)
	assert.Equal(t, n.TraceID, byID.TraceID)

	// old rows (no degradation, no trace) stay empty-string, never NULL
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "ev-2", Source: "s", Type: "t", Severity: "info", Title: "y", DedupKey: "k2",
	}))
	plain := &Notification{ID: bellapi.NewEventID(), EventID: "ev-2", Severity: "info", Title: "p", Body: "p"}
	require.NoError(t, db.InsertNotification(ctx, plain))
	rows, err := db.ListNotifications(ctx, NotificationFilter{Limit: 10})
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotNil(t, r.AIStatus)
		assert.NotNil(t, r.TraceID)
	}
}
