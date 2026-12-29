package channel

// apprise_api.go: thin bridge to a user-run Apprise API instance
// (caronc/apprise-api). Bell stays single-binary -- the operator runs
// Apprise with its 200+ service formats and registers a stateless storage
// key per Bell channel or subscriber; Bell just POSTs the notification.
// The notification type maps from severity: info | success | failure |
// warning.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "apprise_api",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"key"},
		Docs:         "docs/channels.md",
		Summary:      "Apprise API 桥接（用户自跑 Apprise，Bell 保持单二进制）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("apprise_api", buildAppriseAPI)
	RegisterRecipientKeys("apprise_api", "key") // per-person storage key
}

type appriseAPIChannel struct {
	baseURL string
	key     string
	client  *http.Client
}

func buildAppriseAPI(cfg map[string]string) (bellapi.Channel, error) {
	base, err := mustCfg(cfg, "url", "apprise_api")
	if err != nil {
		return nil, err
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel apprise_api: proxy: %w", err)
	}
	return &appriseAPIChannel{
		baseURL: strings.TrimRight(base, "/"),
		key:     cfg["key"], // recipient-optional (mustRecipient at Send)
		client:  client,
	}, nil
}

func (a *appriseAPIChannel) Name() string { return "apprise_api" }

func (a *appriseAPIChannel) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (a *appriseAPIChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(a.key, "key", "apprise_api"); err != nil {
		return err
	}
	payload := map[string]string{
		"title": msg.Title,
		"body":  msg.Body,
		"type":  appriseType(msg),
	}
	_, err := doPostJSON(ctx, a.client, a.baseURL+"/notify/"+url.PathEscape(a.key), payload, nil)
	return err
}

// appriseType maps a Bell message to the Apprise notification type.
func appriseType(msg bellapi.RenderedMessage) string {
	switch {
	case msg.Resolved:
		return "success"
	case msg.Severity == bellapi.SeverityError || msg.Severity == bellapi.SeverityCritical:
		return "failure"
	case msg.Severity == bellapi.SeverityWarning:
		return "warning"
	default:
		return "info"
	}
}
