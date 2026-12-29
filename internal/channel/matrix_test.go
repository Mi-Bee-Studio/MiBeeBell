package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type matrixCapture struct {
	mu      sync.Mutex
	methods []string
	paths   []string
	auths   []string
	bodies  []map[string]any
}

func matrixSrv(t *testing.T) (*httptest.Server, *matrixCapture) {
	t.Helper()
	cap := &matrixCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cap.mu.Lock()
		cap.methods = append(cap.methods, r.Method)
		cap.paths = append(cap.paths, r.URL.Path)
		cap.auths = append(cap.auths, r.Header.Get("Authorization"))
		cap.bodies = append(cap.bodies, body)
		cap.mu.Unlock()
		_, _ = w.Write([]byte(`{"event_id":"$1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestMatrixSend(t *testing.T) {
	srv, cap := matrixSrv(t)
	ch, err := Build("matrix", map[string]string{
		"server": srv.URL, "token": "tkn", "room_id": "!abc:example.org"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		EventID: "ev-1", Title: "T", Body: "B", Severity: bellapi.SeverityError, Lang: "zh-CN"}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 1)
	assert.Equal(t, "PUT", cap.methods[0], "Matrix events go out as PUT")
	assert.Equal(t, "/_matrix/client/v3/rooms/!abc:example.org/send/m.room.message/ev-1", cap.paths[0],
		"room id rides the path (RFC 3986 sub-delims stay raw); txnId derives from the event id")
	assert.Equal(t, "Bearer tkn", cap.auths[0])
	assert.Equal(t, "T\nB", cap.bodies[0]["body"])
}

func TestMatrixTxnFallback(t *testing.T) {
	srv, cap := matrixSrv(t)
	ch, err := Build("matrix", map[string]string{
		"server": srv.URL, "token": "tkn", "room_id": "!r:example.org"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "T", Body: "B", Severity: bellapi.SeverityError}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Contains(t, cap.paths[0], "bell-", "no event id -> random txn")
}

func TestMatrixEmptyRoom(t *testing.T) {
	srv, _ := matrixSrv(t)
	ch, err := Build("matrix", map[string]string{"server": srv.URL, "token": "tkn"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestMatrixRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errcode":"M_LIMIT_EXCEEDED"}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("matrix", map[string]string{
		"server": srv.URL, "token": "tkn", "room_id": "!r:example.org"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 429")
	assert.NotContains(t, err.Error(), "tkn")
}

func TestMatrixBuildErrors(t *testing.T) {
	_, err := Build("matrix", map[string]string{"token": "tkn"})
	assert.ErrorContains(t, err, `"server"`)
	_, err = Build("matrix", map[string]string{"server": "http://m.org"})
	assert.ErrorContains(t, err, `"token"`)
}
