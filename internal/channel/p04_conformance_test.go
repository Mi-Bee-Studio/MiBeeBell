package channel_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugintest"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// p04Message is the shared fixture message for the v0.3.1 channel batch.
func p04Message() bellapi.RenderedMessage {
	return bellapi.RenderedMessage{Title: "摄像头cam-1 掉线", Body: "NVR-01 失联",
		Severity: bellapi.SeverityError, Lang: "zh-CN"}
}

func TestQQBotConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "qqbot",
		Config:      map[string]string{"app_id": "A1", "secret": "s3cr3t", "openid": "U1", "target": "user"},
		APIBaseKey:  "api_base",
		Credentials: []string{"s3cr3t"},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			// the api_base override also carries the token endpoint
			if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
				_, _ = w.Write([]byte(`{"access_token":"AT","expires_in":7200}`))
				return
			}
			_, _ = w.Write([]byte(`{"err_code":0}`))
		},
		Message: p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "qqbot", ch.Name())
}

func TestGotifyConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "gotify",
		Config:      map[string]string{"server": "http://placeholder", "token": "tkn"},
		APIBaseKey:  "server",
		Credentials: []string{"tkn"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "gotify", ch.Name())
}

func TestHomeAssistantConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "home_assistant",
		Config:      map[string]string{"server": "http://placeholder", "token": "tkn", "service": "notify.x"},
		APIBaseKey:  "server",
		Credentials: []string{"tkn"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "home_assistant", ch.Name())
}
