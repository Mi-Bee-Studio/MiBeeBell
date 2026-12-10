package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func centerEvent(id string, now time.Time) *bellapi.Event {
	return &bellapi.Event{
		ID: id, Source: "mibee-nvr", SourceRef: "cam-1", Type: "motion.person",
		Severity: "warning", Title: "t", Body: "b", DedupKey: "dk-" + id,
		SnapshotURL: "http://nvr/" + id + ".jpg", FiredAt: now, CreatedAt: now,
	}
}

func postAuthed(t *testing.T, mux http.Handler, token, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestNotificationCenterEndpoints(t *testing.T) {
	db, mux, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.InsertEvent(ctx, centerEvent("evt-1", now)))
	n1 := &store.Notification{ID: "n1", EventID: "evt-1", Severity: "warning",
		Title: "t", Body: "b", Lang: "zh-CN", CreatedAt: now,
		SnapshotURL: "http://nvr/evt-1.jpg", Source: "mibee-nvr", SourceRef: "cam-1"}
	require.NoError(t, db.InsertNotification(ctx, n1))

	// unread pull: rows carry the client-stable fields (api.md §4)
	w, body := get(t, mux, token, "/api/v1/notifications?unread=1")
	require.Equal(t, http.StatusOK, w.Code)
	rows := body["notifications"].([]any)
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	assert.Equal(t, "http://nvr/evt-1.jpg", row["SnapshotURL"])
	assert.Equal(t, "mibee-nvr", row["Source"])
	assert.Equal(t, "cam-1", row["SourceRef"])
	assert.Nil(t, row["ReadAt"])

	// mark read → idempotent
	assert.Equal(t, http.StatusOK, postAuthed(t, mux, token, "/api/v1/notifications/n1/read", "").Code)
	assert.Equal(t, http.StatusOK, postAuthed(t, mux, token, "/api/v1/notifications/n1/read", "").Code)

	w, body = get(t, mux, token, "/api/v1/notifications?unread=1")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, body["notifications"])
	_, body = get(t, mux, token, "/api/v1/notifications")
	row = body["notifications"].([]any)[0].(map[string]any)
	assert.NotNil(t, row["ReadAt"])

	// unknown id → 404
	assert.Equal(t, http.StatusNotFound, postAuthed(t, mux, token, "/api/v1/notifications/ghost/read", "").Code)
}

func TestFeedbackEndpoint(t *testing.T) {
	db, mux, token := newTestAPI(t)
	ctx := context.Background()
	now := time.Now()
	ev := centerEvent("evt-9", now)
	ev.Source = "mibee-steward"
	require.NoError(t, db.InsertEvent(ctx, ev))
	n9 := &store.Notification{ID: "n9", EventID: "evt-9", Severity: "error",
		Title: "t", Body: "b", Lang: "zh-CN", CreatedAt: now, Source: ev.Source}
	require.NoError(t, db.InsertNotification(ctx, n9))

	assert.Equal(t, http.StatusOK, postAuthed(t, mux, token, "/api/v1/events/evt-9/feedback", `{"action":"ack"}`).Code)
	assert.Equal(t, http.StatusBadRequest, postAuthed(t, mux, token, "/api/v1/events/evt-9/feedback", `{"action":"shrug"}`).Code)
	assert.Equal(t, http.StatusNotFound, postAuthed(t, mux, token, "/api/v1/events/evt-x/feedback", `{"action":"ack"}`).Code)

	fb, err := db.ListFeedback(ctx, "n9")
	require.NoError(t, err)
	require.Len(t, fb, 1)
	assert.Equal(t, "ack", fb[0].Action)
}
