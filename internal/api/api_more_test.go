package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

func TestChannelTestSuccess(t *testing.T) {
	db, h, token := newTestAPI(t)

	var gotPayload map[string]any
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		_ = unmarshalInto(buf[:n], &gotPayload)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "probe", Type: "webhook",
		ConfigJSON: `{"url":"` + target.URL + `"}`, Enabled: true,
	}))

	w, resp := doJSON(t, h, http.MethodPost, "/api/v1/channels/probe/test", token, "{}")
	require.Equal(t, http.StatusOK, w.Code, "%v", resp)
	assert.Equal(t, "sent", resp["status"])
	assert.Contains(t, gotPayload["title"], "MiBeeBell")
}

func TestRuleGetSingleAndEventsMethodGuard(t *testing.T) {
	_, h, token := newTestAPI(t)

	w, _ := doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"get-me","Match":{"source":"x"},"Channels":["c"]}`)
	require.Equal(t, http.StatusCreated, w.Code)

	w, body := get(t, h, token, "/api/v1/rules/1")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "get-me", body["Name"])

	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/events", token, "{}")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestStreamPublishesToSubscriber(t *testing.T) {
	// exercise hub live-subscription path used by /api/stream
	hub := NewHub(4)
	ch, cancel := hub.Subscribe()
	hub.Publish("notification", map[string]string{"id": "live"})
	ev := <-ch
	assert.Equal(t, "notification", ev.Kind)
	cancel()

	// replay after ring rollover keeps newest only
	for i := 0; i < 10; i++ {
		hub.Publish("notification", map[string]int{"seq": i})
	}
	replay := hub.Replay(0)
	require.Len(t, replay, 4)
	var lastSeq struct {
		Seq int `json:"seq"`
	}
	require.NoError(t, unmarshalInto(replay[3].Data, &lastSeq))
	assert.GreaterOrEqual(t, lastSeq.Seq, 6, "ring keeps the newest events")
}
