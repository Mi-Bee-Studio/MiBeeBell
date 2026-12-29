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

func TestAppriseTypeMap(t *testing.T) {
	assert.Equal(t, "info", appriseType(bellapi.RenderedMessage{Severity: bellapi.SeverityInfo}))
	assert.Equal(t, "warning", appriseType(bellapi.RenderedMessage{Severity: bellapi.SeverityWarning}))
	assert.Equal(t, "failure", appriseType(bellapi.RenderedMessage{Severity: bellapi.SeverityError}))
	assert.Equal(t, "failure", appriseType(bellapi.RenderedMessage{Severity: bellapi.SeverityCritical}))
	assert.Equal(t, "success", appriseType(bellapi.RenderedMessage{Severity: bellapi.SeverityCritical, Resolved: true}))
}

func TestAppriseSend(t *testing.T) {
	var gotPath string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"result":true}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("apprise_api", map[string]string{"url": srv.URL + "/", "key": "my key/1"})
	require.NoError(t, err)
	m := msg()
	require.NoError(t, ch.Send(context.Background(), m))
	assert.Equal(t, "/notify/my%20key%2F1", gotPath, "key path-escaped, trailing slash trimmed")
	assert.Equal(t, m.Title, gotBody["title"])
	assert.Equal(t, m.Body, gotBody["body"])
	assert.Equal(t, "failure", gotBody["type"]) // msg() severity is error
}

func TestAppriseEmptyKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":true}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("apprise_api", map[string]string{"url": srv.URL})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestAppriseErrorPassesThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"unknown key"}`))
	}))
	t.Cleanup(srv.Close)
	ch, err := Build("apprise_api", map[string]string{"url": srv.URL, "key": "kk"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 404")
	assert.NotContains(t, err.Error(), "kk")
}

func TestAppriseBuildError(t *testing.T) {
	_, err := Build("apprise_api", map[string]string{})
	assert.ErrorContains(t, err, `"url"`)
}
