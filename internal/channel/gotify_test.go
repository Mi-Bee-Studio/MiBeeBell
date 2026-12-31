package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGotifyPriorityMap(t *testing.T) {
	assert.Equal(t, 3, gotifyPriority(bellapi.SeverityInfo, false))
	assert.Equal(t, 5, gotifyPriority(bellapi.SeverityWarning, false))
	assert.Equal(t, 7, gotifyPriority(bellapi.SeverityError, false))
	assert.Equal(t, 9, gotifyPriority(bellapi.SeverityCritical, false))
	assert.Equal(t, 3, gotifyPriority(bellapi.SeverityCritical, true), "recovery never urgent")
}

func TestGotifySend(t *testing.T) {
	var gotPath, gotToken, gotBodyTitle, gotBodyMessage string
	var gotPriority float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotToken = r.URL.Path, r.URL.Query().Get("token")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotBodyTitle, _ = body["title"].(string)
		gotBodyMessage, _ = body["message"].(string)
		gotPriority, _ = body["priority"].(float64)
		_, _ = w.Write([]byte(`{"id":7}`))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("gotify", map[string]string{"server": srv.URL + "/", "token": "tkn"})
	require.NoError(t, err)
	m := msg()
	require.NoError(t, ch.Send(context.Background(), m))
	assert.Equal(t, "/message", gotPath, "trailing slash trimmed off the server URL")
	assert.Equal(t, "tkn", gotToken)
	assert.Equal(t, m.Title, gotBodyTitle)
	assert.Equal(t, m.Body, gotBodyMessage)
	assert.Equal(t, float64(7), gotPriority) // msg() carries severity error
}

func TestGotifyEmptyToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("gotify", map[string]string{"server": srv.URL})
	require.NoError(t, err, "token is recipient-optional at build")
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestGotifyServerErrorPassesThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("gotify", map[string]string{"server": srv.URL, "token": "tkn"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 500")
	assert.NotContains(t, err.Error(), "tkn")
}
