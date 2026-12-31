package channel_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugintest"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clawbotTestStore is an in-memory session backend. The adapter's interface
// is unexported, but satisfying it by method set lets the external test
// package wire it through the exported SetClawSessions.
type clawbotTestStore struct{}

func (clawbotTestStore) ConsumeClawSession(context.Context, string, string, time.Duration) (string, error) {
	return "CTX", nil
}

func (clawbotTestStore) RefundClawSession(context.Context, string, string) error { return nil }

func TestClawbotConformance(t *testing.T) {
	channel.SetClawSessions(clawbotTestStore{})
	t.Cleanup(func() { channel.SetClawSessions(nil) })
	ch := plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "clawbot",
		Config:      map[string]string{"bot_token": "s3cr3t-token", "openid": "U1"},
		APIBaseKey:  "api_base",
		Credentials: []string{"s3cr3t-token"},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"ret":0}`))
		},
		Message: bellapi.RenderedMessage{Title: "摄像头cam-1 掉线", Body: "NVR-01 失联",
			Severity: bellapi.SeverityError, Lang: "zh-CN"},
	})
	require.NotNil(t, ch)
	assert.Equal(t, "clawbot", ch.Name())
}
