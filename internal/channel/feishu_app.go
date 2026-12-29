package channel

// feishu_app.go: Feishu/Lark enterprise-app messages, direct to members
// (im/v1 text). Cached tenant_access_token (app_id + app_secret, the
// internal endpoint), token-expiry heuristic refresh-once on the
// 9999166x code family. `receive_id` is the per-person override field;
// `receive_id_type` picks open_id (default) / user_id / union_id / email.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

const feishuAppDefaultAPIBase = "https://open.feishu.cn"

func init() {
	manifest := plugin.Manifest{
		Name:         "feishu_app",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret"},
		Docs:         "docs/channels.md",
		Summary:      "飞书企业应用消息（tenant_access_token，直达成员）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("feishu_app", buildFeishuApp)
	RegisterRecipientKeys("feishu_app", "receive_id")
}

type feishuAppToken struct {
	mu      sync.Mutex
	client  *http.Client
	apiBase string
	appID   string
	secret  string
	token   string
	expiry  time.Time
}

func (t *feishuAppToken) fetchToken(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expiry) {
		return t.token, nil
	}
	raw, err := doPostJSON(ctx, t.client, t.apiBase+"/open-apis/auth/v3/tenant_access_token/internal",
		map[string]string{"app_id": t.appID, "app_secret": t.secret}, nil)
	if err != nil {
		return "", fmt.Errorf("feishu_app gettoken: %w", err)
	}
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("feishu_app gettoken decode: %w", err)
	}
	if out.Code != 0 {
		return "", fmt.Errorf("feishu_app gettoken: code %d: %s", out.Code, out.Msg)
	}
	if out.TenantAccessToken == "" {
		return "", fmt.Errorf("feishu_app gettoken: no tenant_access_token")
	}
	exp := out.Expire
	if exp <= 0 {
		exp = 7200
	}
	ttl := time.Duration(exp)*time.Second - 5*time.Minute
	if ttl < time.Minute {
		ttl = time.Duration(exp) * time.Second / 2
	}
	t.token = out.TenantAccessToken
	t.expiry = time.Now().Add(ttl)
	return t.token, nil
}

func (t *feishuAppToken) invalidate() {
	t.mu.Lock()
	t.token, t.expiry = "", time.Time{}
	t.mu.Unlock()
}

// feishuTokenInvalid reports the tenant-token-expired code family
// (heuristic refresh set, mirrors wecom 40014/42001).
func feishuTokenInvalid(code int) bool {
	switch code {
	case 99991661, 99991662, 99991663, 99991664:
		return true
	}
	return false
}

type feishuAppChannel struct {
	appID         string
	secret        string
	apiBase       string
	receiveID     string
	receiveIDType string
	client        *http.Client
	tok           *feishuAppToken
}

func buildFeishuApp(cfg map[string]string) (bellapi.Channel, error) {
	appID, err := mustCfg(cfg, "app_id", "feishu_app")
	if err != nil {
		return nil, err
	}
	secret, err := mustCfg(cfg, "secret", "feishu_app")
	if err != nil {
		return nil, err
	}
	ridType := strings.TrimSpace(cfg["receive_id_type"])
	switch ridType {
	case "":
		ridType = "open_id"
	case "open_id", "user_id", "union_id", "email":
	default:
		return nil, fmt.Errorf("channel feishu_app: receive_id_type must be one of open_id|user_id|union_id|email, got %q", ridType)
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = feishuAppDefaultAPIBase
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel feishu_app: proxy: %w", err)
	}
	return &feishuAppChannel{
		appID:         appID,
		secret:        secret,
		apiBase:       apiBase,
		receiveID:     cfg["receive_id"], // recipient-optional (mustRecipient at Send)
		receiveIDType: ridType,
		client:        client,
		tok: &feishuAppToken{client: client, apiBase: apiBase,
			appID: appID, secret: secret},
	}, nil
}

func (c *feishuAppChannel) Name() string { return "feishu_app" }

func (c *feishuAppChannel) RateLimit() (int, time.Duration) { return 60, time.Minute }

func (c *feishuAppChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.receiveID, "receive_id", "feishu_app"); err != nil {
		return err
	}
	inner, err := json.Marshal(map[string]string{"text": msg.Title + "\n" + msg.Body})
	if err != nil {
		return fmt.Errorf("feishu_app: content marshal: %w", err)
	}
	payload := struct {
		ReceiveID string `json:"receive_id"`
		MsgType   string `json:"msg_type"`
		Content   string `json:"content"`
	}{ReceiveID: c.receiveID, MsgType: "text", Content: string(inner)}

	err = c.sendWith(ctx, payload)
	if err != nil && feishuAppNeedsRefresh(err) {
		c.tok.invalidate()
		if _, err2 := c.tok.fetchToken(ctx); err2 == nil {
			return c.sendWith(ctx, payload)
		}
	}
	return err
}

func (c *feishuAppChannel) sendWith(ctx context.Context, payload any) error {
	tok, err := c.tok.fetchToken(ctx)
	if err != nil {
		return err
	}
	raw, err := doPostJSON(ctx, c.client,
		c.apiBase+"/open-apis/im/v1/messages?receive_id_type="+url.QueryEscape(c.receiveIDType),
		payload, map[string]string{"Authorization": "Bearer " + tok})
	if err != nil {
		return err
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Code != 0 {
		return fmt.Errorf("http 400: feishu_app code %d: %.120s", env.Code, env.Msg)
	}
	return nil
}

// feishuAppNeedsRefresh sniffs the envelope error text produced by sendWith.
func feishuAppNeedsRefresh(err error) bool {
	if err == nil {
		return false
	}
	for _, code := range []int{99991661, 99991662, 99991663, 99991664} {
		if strings.Contains(err.Error(), fmt.Sprintf("code %d", code)) {
			return true
		}
	}
	return false
}
