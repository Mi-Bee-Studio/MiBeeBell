package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDingtalkUnsignedPath(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okBody()))
	}))
	t.Cleanup(srv.Close)

	ch, err := Build("dingtalk_robot", map[string]string{"token": "T", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Contains(t, query, "access_token=T")
	assert.NotContains(t, query, "sign=", "no secret → no signature params")
}

func TestTelegramServerError(t *testing.T) {
	ch, err := Build("telegram", map[string]string{
		"token": "T", "chat_id": "1", "api_base": fakePlatform(t, http.StatusBadGateway, "upstream boom").URL,
	})
	require.NoError(t, err)
	require.ErrorContains(t, ch.Send(context.Background(), msg()), "http 502")
}

func TestWecomNetworkErrorClassified(t *testing.T) {
	// unreachable endpoint → network error (no "http NNN" prefix → retryable)
	ch, err := Build("wecom_robot", map[string]string{"key": "K", "api_base": "http://127.0.0.1:1/nope"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "platform error")
}
