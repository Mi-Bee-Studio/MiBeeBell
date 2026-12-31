package channel

// wechat_mp.go: WeChat mini-program subscribe message (小程序订阅消息) --
// the only official WeChat path reachable without a WeCom identity. One
// authorization = one delivery per (openid, template_id): pair the channel
// with low-frequency critical rules and consider daily_budget_events. The
// operator maps their template's fields in `data` with placeholders
// (${title} ${body} ${content} ${severity} ${time}); the mini program must
// offer a subscribe entry and write each user's openid into Bell
// subscriptions (touser / Overrides).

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

const wechatMPDefaultAPIBase = "https://api.weixin.qq.com"

func init() {
	manifest := plugin.Manifest{
		Name:         "wechat_mp",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret"},
		Docs:         "docs/channels.md",
		Summary:      "微信小程序订阅消息（一次授权一条，建议只挂 critical 低频规则）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("wechat_mp", buildWeChatMP)
	RegisterRecipientKeys("wechat_mp", "touser") // per-person openid
}

type wechatMPToken struct {
	mu      sync.Mutex
	client  *http.Client
	apiBase string
	appID   string
	secret  string
	token   string
	expiry  time.Time
}

func (t *wechatMPToken) fetchToken(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expiry) {
		return t.token, nil
	}
	endpoint := t.apiBase + "/cgi-bin/token?grant_type=client_credential&appid=" +
		url.QueryEscape(t.appID) + "&secret=" + url.QueryEscape(t.secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("wechat_mp gettoken: %w", err)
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
		return "", fmt.Errorf("wechat_mp gettoken decode: %w", err)
	}
	if out.ErrCode != 0 {
		return "", fmt.Errorf("wechat_mp gettoken: errcode %d: %s", out.ErrCode, out.ErrMsg)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("wechat_mp gettoken: no access_token")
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

func (t *wechatMPToken) invalidate() {
	t.mu.Lock()
	t.token, t.expiry = "", time.Time{}
	t.mu.Unlock()
}

// wechatMPTokenInvalid: the access-token-expired errcode family (mirrors
// wecom's 40014/42001).
func wechatMPTokenInvalid(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "errcode 40001") ||
		strings.Contains(s, "errcode 40014") ||
		strings.Contains(s, "errcode 42001")
}

// mpDataValue is one template field: {"value": "..."}.
type mpDataValue struct {
	Value string `json:"value"`
}

type wechatMPChannel struct {
	appID      string
	secret     string
	templateID string
	touser     string
	page       string
	data       map[string]mpDataValue
	apiBase    string
	client     *http.Client
	tok        *wechatMPToken
}

func buildWeChatMP(cfg map[string]string) (bellapi.Channel, error) {
	appID, err := mustCfg(cfg, "appid", "wechat_mp")
	if err != nil {
		return nil, err
	}
	secret, err := mustCfg(cfg, "secret", "wechat_mp")
	if err != nil {
		return nil, err
	}
	templateID, err := mustCfg(cfg, "template_id", "wechat_mp")
	if err != nil {
		return nil, err
	}
	dataRaw, err := mustCfg(cfg, "data", "wechat_mp")
	if err != nil {
		return nil, err
	}
	var data map[string]mpDataValue
	if err := json.Unmarshal([]byte(dataRaw), &data); err != nil {
		return nil, fmt.Errorf("channel wechat_mp: data must be a JSON object like {\"thing1\":{\"value\":\"${content}\"}}: %w", err)
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = wechatMPDefaultAPIBase
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel wechat_mp: proxy: %w", err)
	}
	return &wechatMPChannel{
		appID:      appID,
		secret:     secret,
		templateID: templateID,
		touser:     cfg["touser"], // recipient-optional (mustRecipient at Send)
		page:       cfg["page"],
		data:       data,
		apiBase:    apiBase,
		client:     client,
		tok: &wechatMPToken{client: client, apiBase: apiBase,
			appID: appID, secret: secret},
	}, nil
}

func (w *wechatMPChannel) Name() string { return "wechat_mp" }

func (w *wechatMPChannel) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (w *wechatMPChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(w.touser, "touser", "wechat_mp"); err != nil {
		return err
	}
	data := w.substitute(msg)
	payload := map[string]any{
		"touser":      w.touser,
		"template_id": w.templateID,
		"data":        data,
	}
	if w.page != "" {
		payload["page"] = w.page
	}
	err := w.sendWith(ctx, payload)
	if err != nil && wechatMPTokenInvalid(err) {
		w.tok.invalidate()
		if _, err2 := w.tok.fetchToken(ctx); err2 == nil {
			return w.sendWith(ctx, payload)
		}
	}
	return err
}

func (w *wechatMPChannel) sendWith(ctx context.Context, payload map[string]any) error {
	tok, err := w.tok.fetchToken(ctx)
	if err != nil {
		return err
	}
	raw, err := doPostJSON(ctx, w.client,
		w.apiBase+"/cgi-bin/message/subscribe/send?access_token="+url.QueryEscape(tok),
		payload, nil)
	if err != nil {
		return err
	}
	var env struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &env) == nil && env.ErrCode != 0 {
		return fmt.Errorf("http 400: wechat_mp errcode %d: %.120s", env.ErrCode, env.ErrMsg)
	}
	return nil
}

// substitute fills the operator's ${...} placeholders per field value.
func (w *wechatMPChannel) substitute(msg bellapi.RenderedMessage) map[string]mpDataValue {
	rep := strings.NewReplacer(
		"${title}", msg.Title,
		"${body}", msg.Body,
		"${content}", strings.TrimSpace(msg.Title+" "+msg.Body),
		"${severity}", msg.Severity,
		"${time}", time.Now().Format("2006-01-02 15:04:05"),
	)
	out := make(map[string]mpDataValue, len(w.data))
	for k, v := range w.data {
		out[k] = mpDataValue{Value: rep.Replace(v.Value)}
	}
	return out
}
