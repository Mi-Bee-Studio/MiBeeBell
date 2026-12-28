package api

import (
	"context"
	"encoding/json"
	"fmt"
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

func doJSON(t *testing.T, h http.Handler, method, path, token string, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var parsed map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &parsed)
	return w, parsed
}

func TestLoginMethodAndBadJSON(t *testing.T) {
	_, h, _ := newTestAPI(t)
	w, _ := doJSON(t, h, http.MethodGet, "/api/v1/auth/login", "", "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", "", "not-json")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestNotificationsAndDeliveriesListing(t *testing.T) {
	db, h, token := newTestAPI(t)

	ev := seedNotification(t, db, "e-out")

	w, body := get(t, h, token, "/api/v1/notifications?limit=10")
	require.Equal(t, http.StatusOK, w.Code)
	list := body["notifications"].([]any)
	require.Len(t, list, 1)

	w, body = get(t, h, token, "/api/v1/deliveries?notification_id="+ev)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, body["deliveries"])

	// method guards
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/notifications", token, "{}")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/deliveries", token, "{}")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func seedNotification(t *testing.T, db *store.DB, eventID string) string {
	t.Helper()

	require.NoError(t, db.InsertEvent(context.Background(), mustEvent(eventID)))
	n := &store.Notification{ID: eventID + "-n", EventID: eventID, Severity: "error", Title: "t", Body: "b"}
	require.NoError(t, db.InsertNotification(context.Background(), n))
	return n.ID
}

func TestRulesValidationAndChannelsCRUD(t *testing.T) {
	_, h, token := newTestAPI(t)

	// rule without channels → 400
	w, _ := doJSON(t, h, http.MethodPost, "/api/v1/rules", token, `{"Name":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// bad rule id → 400
	w, _ = doJSON(t, h, http.MethodPut, "/api/v1/rules/abc", token, `{}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// missing rule GET → 404
	w, _ = get(t, h, token, "/api/v1/rules/42")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// channel create/list/update/delete via API
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"api-ch","Type":"webhook","ConfigJSON":"{\"url\":\"http://127.0.0.1:9/x\"}"}`)
	require.Equal(t, http.StatusCreated, w.Code)

	_, body := get(t, h, token, "/api/v1/channels")
	require.Len(t, body["channels"].([]any), 1)
	id := int64(body["channels"].([]any)[0].(map[string]any)["ID"].(float64))

	w, _ = doJSON(t, h, http.MethodPut, "/api/v1/channels/"+itoa(id), token,
		`{"Name":"api-ch2","Type":"webhook","ConfigJSON":"{\"url\":\"http://127.0.0.1:9/y\"}","Enabled":true}`)
	require.Equal(t, http.StatusOK, w.Code)

	w, _ = doJSON(t, h, http.MethodDelete, "/api/v1/channels/"+itoa(id), token, "")
	require.Equal(t, http.StatusOK, w.Code)

	// channel create validation
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/channels", token, `{"Name":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// channels bad id
	w, _ = doJSON(t, h, http.MethodPut, "/api/v1/channels/zz", token, "{}")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSilencesValidation(t *testing.T) {
	_, h, token := newTestAPI(t)

	// bad duration
	w, _ := doJSON(t, h, http.MethodPost, "/api/v1/silences", token, `{"dedup_key":"k","duration":"1x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// ends before starts
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"starts_at":9466848000000,"ends_at":9466847000000}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// bad id delete
	w, _ = doJSON(t, h, http.MethodDelete, "/api/v1/silences/zz", token, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// method guard
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/silences/1", token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestSSEStreamReplay(t *testing.T) {
	db, h, token := newTestAPI(t)

	// login again for a stream token
	w, _ := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", "", `{"password":"pw123"}`)
	require.Equal(t, http.StatusOK, w.Code)
	// grab stream token via the refresh endpoint
	w, resp := doJSON(t, h, http.MethodPost, "/api/v1/auth/stream-token", token, "")
	require.Equal(t, http.StatusOK, w.Code)
	streamToken := resp["stream_token"].(string)

	// publish something into the hub is not directly reachable here; instead
	// assert that a valid stream token gets an event-stream response.
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/stream?token="+streamToken, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")

	// invalid stream token rejected
	req2 := httptest.NewRequest(http.MethodGet, "/api/stream?token=nope", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusUnauthorized, rec2.Code)
	_ = db
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func mustEvent(id string) *bellapi.Event {
	now := time.Now()
	return &bellapi.Event{
		ID: id, Source: "mibee-nvr", Type: "health.lost",
		Severity: "error", Title: "down", DedupKey: "k", FiredAt: now, CreatedAt: now,
	}
}

// TestSilenceDailyWindow pins the REST gap closure (#1): a daily
// "HH:MM-HH:MM" window (wrapping midnight supported by the gate) is now
// creatable via POST /api/v1/silences and round-trips in the list.
func TestSilenceDailyWindow(t *testing.T) {
	_, h, token := newTestAPI(t)

	w, body := doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
		`{"cron":"23:00-06:00","comment":"nightly maintenance"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, "23:00-06:00", body["CronExpr"])
	assert.Equal(t, "nightly maintenance", body["Comment"])

	_, body = get(t, h, token, "/api/v1/silences")
	require.Len(t, body["silences"].([]any), 1)

	for _, bad := range []string{"23:00", "25:00-06:00", "23:00-6x:00", "garbage"} {
		wb, _ := doJSON(t, h, http.MethodPost, "/api/v1/silences", token,
			fmt.Sprintf(`{"cron":%q}`, bad))
		assert.Equal(t, http.StatusBadRequest, wb.Code, "cron %q", bad)
	}
}
