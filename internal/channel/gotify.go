package channel

// gotify.go: self-hosted Gotify push (https://gotify.net). severity maps to
// the Gotify priority scale: info 3, warning 5, error 7, critical 9; a
// Resolved notice never exceeds 3 (the recovery contract: never as urgent
// as the fault that preceded it).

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
		Name:         "gotify",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"token"},
		Docs:         "docs/channels.md",
		Summary:      "Gotify 自托管推送（severity 映射 priority）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("gotify", buildGotify)
	// per-person application token (the bark "key" pattern): one Gotify
	// server, each subscriber their own app token.
	RegisterRecipientKeys("gotify", "token")
}

type gotifyChannel struct {
	server string
	token  string
	client *http.Client
}

func buildGotify(cfg map[string]string) (bellapi.Channel, error) {
	server, err := mustCfg(cfg, "server", "gotify")
	if err != nil {
		return nil, err
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel gotify: proxy: %w", err)
	}
	return &gotifyChannel{
		server: strings.TrimRight(server, "/"),
		token:  cfg["token"], // recipient-optional (mustRecipient at Send)
		client: client,
	}, nil
}

func (g *gotifyChannel) Name() string { return "gotify" }

func (g *gotifyChannel) RateLimit() (int, time.Duration) { return 60, time.Minute }

func (g *gotifyChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(g.token, "token", "gotify"); err != nil {
		return err
	}
	payload := map[string]any{
		"title":    msg.Title,
		"message":  msg.Body,
		"priority": gotifyPriority(msg.Severity, msg.Resolved),
	}
	return postJSON(ctx, g.client, g.server+"/message?token="+url.QueryEscape(g.token), payload)
}

// gotifyPriority maps a Bell severity to the Gotify 1..10 scale; recovery
// notices cap at 3.
func gotifyPriority(severity string, resolved bool) int {
	p := 3
	switch severity {
	case bellapi.SeverityWarning:
		p = 5
	case bellapi.SeverityError:
		p = 7
	case bellapi.SeverityCritical:
		p = 9
	}
	if resolved {
		p = 3
	}
	return p
}
