package channel

// dingtalk_app.go: DingTalk enterprise-app messages, direct to members --
// the wecom_app sibling. Cached access token (appkey + appsecret ->
// gettoken), then topapi asyncsend_v2 with agent_id + userid_list. The
// token-expiry heuristic (errcode 60103/40014/42001) mirrors wecom's
// 40014/42001 invalidate-and-retry-once.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

const dingtalkAppDefaultAPIBase = "https://oapi.dingtalk.com"

func init() {
	manifest := plugin.Manifest{
		Name:         "dingtalk_app",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret"},
		Docs:         "docs/channels.md",
		Summary:      "钉钉企业应用消息（token 缓存，直达成员）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("dingtalk_app", buildDingTalkApp)
	RegisterRecipientKeys("dingtalk_app", "to_user") // per-person userid
}

type dingTalkAppToken struct {
	mu      sync.Mutex
	client  *http.Client
	apiBase string
	appKey  string
	secret  string
	token   string
	expiry  time.Time
}

func (t *dingTalkAppToken) fetchToken(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expiry) {
		return t.token, nil
	}
	endpoint := t.apiBase + "/gettoken?appkey=" + url.QueryEscape(t.appKey) +
		"&appsecret=" + url.QueryEscape(t.secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("dingtalk_app gettoken: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	var out struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("dingtalk_app gettoken decode: %w", err)
	}
	if out.ErrCode != 0 {
		return "", fmt.Errorf("dingtalk_app gettoken: code %d: %s", out.ErrCode, out.ErrMsg)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("dingtalk_app gettoken: no access_token")
	}
	exp := out.ExpiresIn
	if exp <= 0 {
		exp = 7200
	}
	ttl := time.Duration(exp)*time.Second - 5*time.Minute
	if ttl < time.Minute {
		ttl = time.Duration(exp) * time.Second / 2
	}
	t.token = out.AccessToken
	t.expiry = time.Now().Add(ttl)
	return t.token, nil
}

func (t *dingTalkAppToken) invalidate() {
	t.mu.Lock()
	t.token, t.expiry = "", time.Time{}
	t.mu.Unlock()
}

// dingTalkTokenInvalid sniffs the errcode family that means "refresh the
// access token and retry once" (heuristic, mirrors wecom 40014/42001).
func dingTalkTokenInvalid(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "code 60103") ||
		strings.Contains(s, "code 40014") ||
		strings.Contains(s, "code 42001")
}

type dingTalkAppChannel struct {
	appKey  string
	secret  string
	apiBase string
	agentID string
	toUser  string
	client  *http.Client
	tok     *dingTalkAppToken
}

func buildDingTalkApp(cfg map[string]string) (bellapi.Channel, error) {
	appKey, err := mustCfg(cfg, "app_key", "dingtalk_app")
	if err != nil {
		return nil, err
	}
	secret, err := mustCfg(cfg, "secret", "dingtalk_app")
	if err != nil {
		return nil, err
	}
	agentID, err := mustCfg(cfg, "agent_id", "dingtalk_app")
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = dingtalkAppDefaultAPIBase
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel dingtalk_app: proxy: %w", err)
	}
	return &dingTalkAppChannel{
		appKey:  appKey,
		secret:  secret,
		apiBase: apiBase,
		agentID: agentID,
		toUser:  cfg["to_user"], // recipient-optional (mustRecipient at Send)
		client:  client,
		tok: &dingTalkAppToken{client: client, apiBase: apiBase,
			appKey: appKey, secret: secret},
	}, nil
}

func (c *dingTalkAppChannel) Name() string { return "dingtalk_app" }

func (c *dingTalkAppChannel) RateLimit() (int, time.Duration) { return 60, time.Minute }

func (c *dingTalkAppChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.toUser, "to_user", "dingtalk_app"); err != nil {
		return err
	}
	payload := map[string]any{
		"agent_id":    c.agentID,
		"userid_list": c.toUser,
		"msg": map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": msg.Title + "\n" + msg.Body},
		},
	}
	err := c.sendWith(ctx, payload)
	if err != nil && dingTalkTokenInvalid(err) {
		c.tok.invalidate()
		if tok2, err2 := c.tok.fetchToken(ctx); err2 == nil {
			_ = tok2
			return c.sendWith(ctx, payload)
		}
	}
	return err
}

func (c *dingTalkAppChannel) sendWith(ctx context.Context, payload map[string]any) error {
	tok, err := c.tok.fetchToken(ctx)
	if err != nil {
		return err
	}
	return postJSON(ctx, c.client,
		c.apiBase+"/topapi/message/corp/asyncsend_v2?access_token="+url.QueryEscape(tok),
		payload)
}
