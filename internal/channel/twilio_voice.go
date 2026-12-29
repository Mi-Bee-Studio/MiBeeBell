package channel

// twilio_voice.go: Twilio voice calls for the critical escalation chain --
// a midnight critical that must wake someone reads better as a phone call
// than an SMS. The spoken text is the rendered title + body wrapped in a
// minimal TwiML <Say> (language follows the message language). Paid and
// loud: hang the channel off escalate_to and set daily_budget_events.

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

const twilioVoiceDefaultAPIBase = "https://api.twilio.com"

func init() {
	manifest := plugin.Manifest{
		Name:         "twilio_voice",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"auth_token"},
		Docs:         "docs/channels.md",
		Summary:      "Twilio 语音电话（critical 升级链专用，付费，建议日预算）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("twilio_voice", buildTwilioVoice)
	RegisterRecipientKeys("twilio_voice", "to") // per-person phone via subscriptions
}

type twilioVoiceChannel struct {
	accountSID string
	authToken  string
	from       string
	to         string
	apiBase    string
	client     *http.Client
}

func buildTwilioVoice(cfg map[string]string) (bellapi.Channel, error) {
	sid, err := mustCfg(cfg, "account_sid", "twilio_voice")
	if err != nil {
		return nil, err
	}
	tok, err := mustCfg(cfg, "auth_token", "twilio_voice")
	if err != nil {
		return nil, err
	}
	from, err := mustCfg(cfg, "from", "twilio_voice")
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = twilioVoiceDefaultAPIBase
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel twilio_voice: proxy: %w", err)
	}
	return &twilioVoiceChannel{
		accountSID: sid,
		authToken:  tok,
		from:       from,
		to:         cfg["to"], // recipient-optional (mustRecipient at Send)
		apiBase:    apiBase,
		client:     client,
	}, nil
}

func (c *twilioVoiceChannel) Name() string { return "twilio_voice" }

func (c *twilioVoiceChannel) RateLimit() (int, time.Duration) { return 10, time.Minute }

func (c *twilioVoiceChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.to, "to", "twilio_voice"); err != nil {
		return err
	}
	spoken := msg.Title + ". " + msg.Body
	var buf bytes.Buffer
	if err := xml.EscapeText(&buf, []byte(spoken)); err != nil { // #nosec G203 -- no error content escapes
		return fmt.Errorf("twilio_voice: escape: %w", err)
	}
	lang := "en-US"
	if strings.HasPrefix(strings.ToLower(msg.Lang), "zh") {
		lang = "zh-CN"
	}
	twiml := "<Response><Say language=\"" + lang + "\">" + buf.String() + "</Say></Response>"
	form := url.Values{}
	form.Set("To", c.to)
	form.Set("From", c.from)
	form.Set("Twiml", twiml)
	endpoint := c.apiBase + "/2010-04-01/Accounts/" + url.PathEscape(c.accountSID) + "/Calls.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.SetBasicAuth(c.accountSID, c.authToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("twilio_voice: post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	return nil
}
