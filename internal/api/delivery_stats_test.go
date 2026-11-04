package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func TestDeliveryStatsEndpoint(t *testing.T) {
	db, h, token := newTestAPI(t)
	ctx := context.Background()

	ev := &bellapi.Event{ID: bellapi.NewEventID(), Source: "s", Type: "t",
		Severity: bellapi.SeverityInfo, Title: "x", DedupKey: "k", FiredAt: time.Now()}
	require.NoError(t, db.InsertEvent(ctx, ev))
	n := &store.Notification{ID: bellapi.NewEventID(), EventID: ev.ID, Severity: "info", Title: "t", Body: "b"}
	require.NoError(t, db.InsertNotification(ctx, n))
	for _, st := range []string{"sent", "sent", "failed"} {
		require.NoError(t, db.InsertDelivery(ctx, &store.Delivery{
			NotificationID: n.ID, ChannelName: "ops-webhook", Status: st, Attempt: 1,
		}))
	}

	// happy path: one bucket per channel with the three counters
	w, body := get(t, h, token, "/api/v1/deliveries/stats?hours=24")
	require.Equal(t, http.StatusOK, w.Code)
	list, ok := body["stats"].([]any)
	require.True(t, ok, "response must carry a stats array, got %v", body)
	require.Len(t, list, 1)
	row := list[0].(map[string]any)
	assert.Equal(t, "ops-webhook", row["Channel"])
	assert.EqualValues(t, 2, row["Sent"])
	assert.EqualValues(t, 1, row["Failed"])
	assert.EqualValues(t, 0, row["Skipped"])

	// method guard
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/deliveries/stats", token, "{}")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// auth guard
	w2, _ := get(t, h, "", "/api/v1/deliveries/stats")
	assert.Equal(t, http.StatusUnauthorized, w2.Code)

	// bogus hours falls back to the default window (200, not 4xx)
	w, _ = get(t, h, token, "/api/v1/deliveries/stats?hours=-5")
	assert.Equal(t, http.StatusOK, w.Code)
}
