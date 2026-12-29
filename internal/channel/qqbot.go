package channel

// qqbot.go: QQ official bot channel (QQ Open Platform Bot API v2) -- active
// push to a group chat (group_openid) or a single chat (user openid).
// Purely stateless HTTP with a cached app access token (the wecom_app
// pattern), so it cold-starts unattended -- the key difference from the
// experimental clawbot channel. Recipients are openids (NOT QQ numbers);
// platform caps per relationship: ~20 messages/min, 1000 per group or
// friend per day, hence the conservative 20/min rate declaration. Active
// messaging must be enabled in the bot console (error 40034105 otherwise)
// and message content carrying URLs needs the domains registered.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

const (
	qqbotDefaultAPIBase  = "https://api.sgroup.qq.com"
	qqbotDefaultTokenURL = "https://api.bot.qq.com/app/getAppAccessToken" // #nosec G101 -- URL endpoint constant, not a credential
)

func init() {
	manifest := plugin.Manifest{
		Name:         "qqbot",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret"},
		Docs:         "docs/channels.md",
		Summary:      "QQ 官方机器人主动推送（群聊/单聊 openid，个人主体可建）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err) // init-time contract violation -- fail loudly, not silently
	}
	Register("qqbot", buildQQBot)
	RegisterRecipientKeys("qqbot", "openid") // per-person user openid via subscriptions
}

// qqbotToken caches the app access token (client-credentials: appId +
// clientSecret -> getAppAccessToken). expires_in arrives as a number or a
// quoted string, so it is decoded through json.RawMessage.
type qqbotToken struct {
	mu     sync.Mutex
	client *http.Client
	turl   string
	appID  string
	secret string
	token  string
	expiry time.Time
}

func (t *qqbotToken) fetchToken(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expiry) {
		return t.token, nil
	}
	raw, err := doPostJSON(ctx, t.client, t.turl,
		map[string]string{"appId": t.appID, "clientSecret": t.secret}, nil)
	if err != nil {
		return "", fmt.Errorf("qqbot gettoken: %w", err)
	}
	var out struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("qqbot gettoken decode: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("qqbot gettoken: response carries no access_token")
	}
	exp := 7200
	if v, err := strconv.Atoi(strings.Trim(strings.TrimSpace(string(out.ExpiresIn)), "\"")); err == nil && v > 0 {
		exp = v
	}
	ttl := time.Duration(exp)*time.Second - 5*time.Minute // refresh early
	if ttl < time.Minute {
		ttl = time.Duration(exp) * time.Second / 2
	}
	t.token = out.AccessToken
	t.expiry = time.Now().Add(ttl)
	return t.token, nil
}

func (t *qqbotToken) invalidate() {
	t.mu.Lock()
	t.token, t.expiry = "", time.Time{}
	t.mu.Unlock()
}

// qqbotTokenInvalid reports "refresh the app token and retry once"
// conditions (the wecom_app 40014/42001 pattern): HTTP 401 or err_code
// 100030 (invalid access token).
func qqbotTokenInvalid(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.HasPrefix(s, "http 401") || strings.Contains(s, "err_code 100030")
}

type qqbotChannel struct {
	appID   string
	secret  string
	apiBase string
	target  string // "group" | "user"
	openid  string
	client  *http.Client
	tok     *qqbotToken
	mu      sync.Mutex
	seq     int
}

func buildQQBot(cfg map[string]string) (bellapi.Channel, error) {
	appID, err := mustCfg(cfg, "app_id", "qqbot")
	if err != nil {
		return nil, err
	}
	secret, err := mustCfg(cfg, "secret", "qqbot")
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(cfg["target"])
	switch target {
	case "":
		target = "user"
	case "user", "group":
	default:
		return nil, fmt.Errorf("channel qqbot: target must be \"group\" or \"user\", got %q", target)
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = qqbotDefaultAPIBase
	}
	// When the API base is overridden (tests, gateways), the token endpoint
	// follows it -- one override wires the whole bot.
	tokenURL := strings.TrimSpace(cfg["token_url"])
	if tokenURL == "" {
		if apiBase != qqbotDefaultAPIBase {
			tokenURL = apiBase + "/app/getAppAccessToken"
		} else {
			tokenURL = qqbotDefaultTokenURL
		}
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel qqbot: proxy: %w", err)
	}
	return &qqbotChannel{
		appID:   appID,
		secret:  secret,
		apiBase: apiBase,
		target:  target,
		openid:  cfg["openid"], // recipient-optional (mustRecipient at Send)
		client:  client,
		tok:     &qqbotToken{client: client, turl: tokenURL, appID: appID, secret: secret},
	}, nil
}

func (c *qqbotChannel) Name() string { return "qqbot" }

func (c *qqbotChannel) RateLimit() (int, time.Duration) {
	return 20, time.Minute // platform: 20 msgs/min per relationship, 1000/day
}

func (c *qqbotChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.openid, "openid", "qqbot"); err != nil {
		return err
	}
	tok, err := c.tok.fetchToken(ctx)
	if err != nil {
		return err
	}
	err = c.sendOnce(ctx, tok, msg)
	if err != nil && qqbotTokenInvalid(err) {
		c.tok.invalidate()
		if tok2, err2 := c.tok.fetchToken(ctx); err2 == nil {
			return c.sendOnce(ctx, tok2, msg)
		}
	}
	return err
}

func (c *qqbotChannel) sendOnce(ctx context.Context, appToken string, msg bellapi.RenderedMessage) error {
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()
	inner, err := json.Marshal(map[string]string{"content": msg.Title + "\n" + msg.Body})
	if err != nil {
		return fmt.Errorf("qqbot: content marshal: %w", err)
	}
	prefix := "/v2/users/"
	if c.target == "group" {
		prefix = "/v2/groups/"
	}
	payload := struct {
		MsgType int    `json:"msg_type"`
		MsgSeq  int    `json:"msg_seq"`
		Content string `json:"content"`
	}{MsgType: 0, MsgSeq: seq, Content: string(inner)}
	raw, err := doPostJSON(ctx, c.client,
		c.apiBase+prefix+url.PathEscape(c.openid)+"/messages",
		payload, map[string]string{"Authorization": "QQBot " + appToken})
	if err != nil {
		return err
	}
	// Rejections ride an in-band err_code envelope even with HTTP 200.
	var env struct {
		ErrCode int    `json:"err_code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &env) == nil && env.ErrCode != 0 {
		if env.ErrCode == 100030 {
			// invalid/expired app token: refreshable condition
			return fmt.Errorf("http 401: qqbot err_code 100030: %.120s", env.Message)
		}
		// 40034105 active-message switch off, 40054013 user refused,
		// 40034101 not a group member, 40054004 no friend relation: permanent.
		return fmt.Errorf("http 400: qqbot err_code %d: %.120s", env.ErrCode, env.Message)
	}
	return nil
}
