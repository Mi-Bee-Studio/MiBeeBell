package channel

// home_assistant.go: Home Assistant notify service push -- alerts land in
// HA and fan out to whatever the service is bound to (mobile app, TTS
// voice, smart displays, light strips). One HA instance, one long-lived
// access token; the per-person dimension is the service target (each
// subscriber may point at their own notify.* service).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "home_assistant",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"token"},
		Docs:         "docs/channels.md",
		Summary:      "Home Assistant notify 服务推送（联动语音播报/屏幕/手机）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("home_assistant", buildHomeAssistant)
	RegisterRecipientKeys("home_assistant", "service") // per-person notify target
}

type homeAssistantChannel struct {
	server  string
	token   string
	service string
	client  *http.Client
}

func buildHomeAssistant(cfg map[string]string) (bellapi.Channel, error) {
	server, err := mustCfg(cfg, "server", "home_assistant")
	if err != nil {
		return nil, err
	}
	token, err := mustCfg(cfg, "token", "home_assistant")
	if err != nil {
		return nil, err
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel home_assistant: proxy: %w", err)
	}
	return &homeAssistantChannel{
		server:  strings.TrimRight(server, "/"),
		token:   token,
		service: cfg["service"], // recipient-optional (mustRecipient at Send)
		client:  client,
	}, nil
}

func (h *homeAssistantChannel) Name() string { return "home_assistant" }

func (h *homeAssistantChannel) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (h *homeAssistantChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(h.service, "service", "home_assistant"); err != nil {
		return err
	}
	payload := map[string]any{
		"title":   msg.Title,
		"message": msg.Body,
		"data": map[string]any{
			"severity":  msg.Severity,
			"dedup_key": msg.DedupKey,
			"resolved":  msg.Resolved,
		},
	}
	_, err := doPostJSON(ctx, h.client, h.server+"/api/services/"+h.service, payload,
		map[string]string{"Authorization": "Bearer " + h.token})
	return err
}
