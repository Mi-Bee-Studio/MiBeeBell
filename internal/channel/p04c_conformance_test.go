package channel_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSMSTencentConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name: "sms_tencent",
		Config: map[string]string{"secret_id": "SID", "secret_key": "ksecret",
			"sdk_app_id": "app", "sign_name": "MiBee", "template_id": "T", "to": "13800000000"},
		APIBaseKey:  "api_base",
		Credentials: []string{"ksecret"},
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Response":{"SendStatusSet":[{"Code":"Ok"}],"RequestId":"r"}}`))
		},
		Message: p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "sms_tencent", ch.Name())
}

func TestWeChatMPConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name: "wechat_mp",
		Config: map[string]string{"appid": "wx1", "secret": "s3cr3t", "template_id": "tpl",
			"touser": "oX1", "data": `{"thing1":{"value":"${content}"}}`},
		APIBaseKey:  "api_base",
		Credentials: []string{"s3cr3t"},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/cgi-bin/token") {
				_, _ = w.Write([]byte(`{"access_token":"TKN","expires_in":7200}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0}`))
		},
		Message: p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "wechat_mp", ch.Name())
}

func TestTwilioVoiceConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name: "twilio_voice",
		Config: map[string]string{"account_sid": "AC123", "auth_token": "t0k3n",
			"from": "+15000000000", "to": "+8613800000000"},
		APIBaseKey:  "api_base",
		Credentials: []string{"t0k3n"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "twilio_voice", ch.Name())
}

func TestIssueConformance(t *testing.T) {
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "issue",
		Config:      map[string]string{"provider": "github", "repo": "o/r", "token": "t0k3n"},
		APIBaseKey:  "api_base",
		Credentials: []string{"t0k3n"},
		Message:     p04Message(),
	})
	require.NotNil(t, ch)
	assert.Equal(t, "issue", ch.Name())
}
