package channel_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatrixConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "matrix",
		Config:      map[string]string{"server": "http://placeholder", "token": "tkn", "room_id": "!r:example.org"},
		APIBaseKey:  "server",
		Credentials: []string{"tkn"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "matrix", ch.Name())
}

func TestAppriseAPIConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "apprise_api",
		Config:      map[string]string{"url": "http://placeholder", "key": "kk"},
		APIBaseKey:  "url",
		Credentials: []string{"kk"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "apprise_api", ch.Name())
}

func TestDingTalkAppConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "dingtalk_app",
		Config:      map[string]string{"app_key": "k", "secret": "s3cr3t", "agent_id": "100", "to_user": "u1"},
		APIBaseKey:  "api_base",
		Credentials: []string{"s3cr3t"},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/gettoken") {
				_, _ = w.Write([]byte(`{"errcode":0,"access_token":"TKN","expires_in":7200}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0}`))
		},
		Message: p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "dingtalk_app", ch.Name())
}

func TestFeishuAppConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "feishu_app",
		Config:      map[string]string{"app_id": "a", "secret": "s3cr3t", "receive_id": "ou_1"},
		APIBaseKey:  "api_base",
		Credentials: []string{"s3cr3t"},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/tenant_access_token") {
				_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"TKN","expire":7200}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0}`))
		},
		Message: p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "feishu_app", ch.Name())
}
