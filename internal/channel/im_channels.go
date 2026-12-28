package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// doPostJSON posts a JSON payload and expects a 2xx, returning the body.
// The HTTP status travels inside the error text ("http NNN") so dispatch's
// retryable() can classify it. hdr adds extra headers (nil for none).
func doPostJSON(ctx context.Context, c *http.Client, endpoint string, payload any, hdr map[string]string) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	return raw, nil
}

// postJSON posts a JSON payload and expects a 2xx; platform error envelopes
// (errcode/code != 0) are errors too.
func postJSON(ctx context.Context, c *http.Client, endpoint string, payload any) error {
	raw, err := doPostJSON(ctx, c, endpoint, payload, nil)
	if err != nil {
		return err
	}
	var envelope struct {
		ErrCode    int    `json:"errcode"`
		Code       int    `json:"code"`
		StatusCode int    `json:"StatusCode"`
		Message    string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		code := 0
		switch {
		case envelope.ErrCode != 0:
			code = envelope.ErrCode
		case envelope.Code != 0:
			code = envelope.Code
		case envelope.StatusCode != 0:
			code = envelope.StatusCode
		}
		if code != 0 {
			// Carry an HTTP-style class so dispatch.retryable classifies the
			// platform rejection: known transient codes (rate limit / busy)
			// map to 503 (retry), everything else to 400 (permanent — bad
			// token, keyword miss, invalid parameter → one attempt only).
			httpCode := 400
			if retryablePlatformCode(code) {
				httpCode = 503
			}
			return fmt.Errorf("http %d: platform error code %d: %.200s", httpCode, code, raw)
		}
	}
	return nil
}

// retryablePlatformCode reports whether a platform error envelope is a
// transient condition worth retrying (rate-limit / system busy). Platform
// credentials and content rejections are permanent.
func retryablePlatformCode(code int) bool {
	switch code {
	case -1, 429, 45009, 11232, 99991400, 130101, 500, 502, 503, 504:
		return true
	}
	return false
}

// ── 企业微信机器人 ────────────────────────────────────────────────────

type wecomRobot struct {
	key     string
	apiBase string
	client  *http.Client
}

func init() {
	Register("wecom_robot", func(cfg map[string]string) (bellapi.Channel, error) {
		key, err := mustCfg(cfg, "key", "wecom_robot")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send"
		}
		return &wecomRobot{key: key, apiBase: base, client: c}, nil
	})
}

func (w *wecomRobot) Name() string { return "wecom_robot" }
func (w *wecomRobot) RateLimit() (int, time.Duration) {
	return 18, time.Minute // official 20/min, safety margin
}

func (w *wecomRobot) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	payload := map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"content": msg.Title + "\n" + msg.Body,
		},
	}
	err := postJSON(ctx, w.client, w.apiBase+"?key="+url.QueryEscape(w.key), payload)
	return err
}

// ── 钉钉机器人（可选加签） ────────────────────────────────────────────

type dingtalkRobot struct {
	token   string
	secret  string
	apiBase string
	client  *http.Client
}

func init() {
	Register("dingtalk_robot", func(cfg map[string]string) (bellapi.Channel, error) {
		token, err := mustCfg(cfg, "token", "dingtalk_robot")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://oapi.dingtalk.com/robot/send"
		}
		return &dingtalkRobot{token: token, secret: cfg["secret"], apiBase: base, client: c}, nil
	})
}

func (d *dingtalkRobot) Name() string { return "dingtalk_robot" }
func (d *dingtalkRobot) RateLimit() (int, time.Duration) {
	return 18, time.Minute
}

func (d *dingtalkRobot) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	endpoint := d.apiBase + "?access_token=" + url.QueryEscape(d.token)
	if d.secret != "" {
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha256.New, []byte(d.secret))
		mac.Write([]byte(ts + "\n" + d.secret))
		sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		endpoint += "&timestamp=" + ts + "&sign=" + url.QueryEscape(sign)
	}
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"title": msg.Title, "text": msg.Title + "\n" + msg.Body},
	}
	err := postJSON(ctx, d.client, endpoint, payload)
	return err
}

// ── 飞书机器人 ────────────────────────────────────────────────────────

type feishuRobot struct {
	webhook string
	secret  string // 可选：签名校验安全模式（加签）
	keyword string // 可选：关键词安全模式——确保文本含该词，否则飞书 19024 拒收
	client  *http.Client
}

func init() {
	Register("feishu_robot", func(cfg map[string]string) (bellapi.Channel, error) {
		hook, err := mustCfg(cfg, "webhook", "feishu_robot")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		return &feishuRobot{webhook: hook, secret: cfg["secret"], keyword: cfg["keyword"], client: c}, nil
	})
}

func (f *feishuRobot) Name() string { return "feishu_robot" }
func (f *feishuRobot) RateLimit() (int, time.Duration) {
	return 18, time.Minute
}

// feishuSign 飞书加签（官方参考实现）：HMAC-SHA256(key=ts+"\n"+secret, msg="") → base64。
func feishuSign(tsSec string, secret string) string {
	mac := hmac.New(sha256.New, []byte(tsSec+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (f *feishuRobot) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	text := msg.Title + "\n" + msg.Body
	// 关键词匹配大小写敏感（实测 MiBeeBell 不命中 bell）；已含则不重复追加
	if f.keyword != "" && !strings.Contains(text, f.keyword) {
		text += "\n" + f.keyword
	}
	payload := map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": text},
	}
	if f.secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = ts
		payload["sign"] = feishuSign(ts, f.secret)
	}
	err := postJSON(ctx, f.client, f.webhook, payload)
	return err
}

// ── Telegram Bot ──────────────────────────────────────────────────────

type telegram struct {
	token   string
	chatID  string
	apiBase string
	client  *http.Client
}

func init() {
	Register("telegram", func(cfg map[string]string) (bellapi.Channel, error) {
		token, err := mustCfg(cfg, "token", "telegram")
		if err != nil {
			return nil, err
		}
		// `chat_id` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's chat id over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://api.telegram.org"
		}
		return &telegram{token: token, chatID: cfg["chat_id"], apiBase: base, client: c}, nil
	})
}

func (g *telegram) Name() string { return "telegram" }
func (g *telegram) RateLimit() (int, time.Duration) {
	return 20, time.Minute
}

func (g *telegram) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(g.chatID, "chat_id", "telegram"); err != nil {
		return err
	}
	// parse_mode=HTML: user content must be escaped or Telegram rejects the
	// message (or mis-parses < > & inside alert titles/bodies).
	payload := map[string]string{
		"chat_id":    g.chatID,
		"text":       html.EscapeString(msg.Title) + "\n" + html.EscapeString(msg.Body),
		"parse_mode": "HTML",
	}
	endpoint := g.apiBase + "/bot" + g.token + "/sendMessage"
	err := postJSON(ctx, g.client, endpoint, payload)
	return err
}

// ── Slack / Discord webhooks ──────────────────────────────────────────

type slackWebhook struct {
	url    string
	client *http.Client
}

func init() {
	Register("slack_webhook", func(cfg map[string]string) (bellapi.Channel, error) {
		u, err := mustCfg(cfg, "url", "slack_webhook")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		return &slackWebhook{url: u, client: c}, nil
	})
}

func (s *slackWebhook) Name() string { return "slack_webhook" }
func (s *slackWebhook) RateLimit() (int, time.Duration) {
	return 60, time.Minute
}

func (s *slackWebhook) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	payload := map[string]string{"text": msg.Title + "\n" + msg.Body}
	err := postJSON(ctx, s.client, s.url, payload)
	return err
}

type discordWebhook struct {
	url    string
	client *http.Client
}

func init() {
	Register("discord_webhook", func(cfg map[string]string) (bellapi.Channel, error) {
		u, err := mustCfg(cfg, "url", "discord_webhook")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		return &discordWebhook{url: u, client: c}, nil
	})
}

func (d *discordWebhook) Name() string { return "discord_webhook" }
func (d *discordWebhook) RateLimit() (int, time.Duration) {
	return 5, time.Minute
}

func (d *discordWebhook) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	payload := map[string]string{"content": msg.Title + "\n" + msg.Body}
	err := postJSON(ctx, d.client, d.url, payload)
	return err
}
