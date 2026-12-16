package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── 企业微信应用消息（自建应用：gettoken 缓存 + message/send）────────

type wecomApp struct {
	corpID  string
	secret  string
	agentID int64
	toUser  string
	apiBase string
	client  *http.Client

	mu          sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

func init() {
	Register("wecom_app", func(cfg map[string]string) (bellapi.Channel, error) {
		corpID, err := mustCfg(cfg, "corpid", "wecom_app")
		if err != nil {
			return nil, err
		}
		secret, err := mustCfg(cfg, "secret", "wecom_app")
		if err != nil {
			return nil, err
		}
		agentRaw, err := mustCfg(cfg, "agentid", "wecom_app")
		if err != nil {
			return nil, err
		}
		agentID, err := strconv.ParseInt(agentRaw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("channel wecom_app: agentid must be numeric, got %q", agentRaw)
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://qyapi.weixin.qq.com"
		}
		toUser := cfg["to_user"]
		if toUser == "" {
			toUser = "@all"
		}
		return &wecomApp{corpID: corpID, secret: secret, agentID: agentID, toUser: toUser, apiBase: base, client: c}, nil
	})
}

func (w *wecomApp) Name() string { return "wecom_app" }
func (w *wecomApp) RateLimit() (int, time.Duration) {
	return 100, time.Minute // 应用消息官方限额较宽，取保守值
}

// token returns a cached access_token, fetching (and caching) as needed.
func (w *wecomApp) token(ctx context.Context) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.accessToken != "" && time.Now().Before(w.tokenExpiry) {
		return w.accessToken, nil
	}
	endpoint := w.apiBase + "/cgi-bin/gettoken?corpid=" + url.QueryEscape(w.corpID) +
		"&corpsecret=" + url.QueryEscape(w.secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gettoken: %w", err)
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
		return "", fmt.Errorf("gettoken decode: %w", err)
	}
	if out.ErrCode != 0 {
		return "", fmt.Errorf("wecom gettoken: code %d: %s", out.ErrCode, out.ErrMsg)
	}
	w.accessToken = out.AccessToken
	ttl := time.Duration(out.ExpiresIn)*time.Second - 5*time.Minute // 提前 5 分钟续
	if ttl < time.Minute {
		ttl = time.Duration(out.ExpiresIn) * time.Second / 2
	}
	w.tokenExpiry = time.Now().Add(ttl)
	return w.accessToken, nil
}

func (w *wecomApp) invalidateToken() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.accessToken = ""
	w.tokenExpiry = time.Time{}
}

func (w *wecomApp) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	payload := map[string]any{
		"touser":  w.toUser,
		"msgtype": "text",
		"agentid": w.agentID,
		"text":    map[string]string{"content": msg.Title + "\n" + msg.Body},
	}
	tok, err := w.token(ctx)
	if err != nil {
		return err
	}
	endpoint := w.apiBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(tok)
	err = postJSON(ctx, w.client, endpoint, payload)
	if err != nil && (wecomTokenInvalid(err)) {
		// 40014/42001：token 失效——失效缓存后取新 token 重试一次
		w.invalidateToken()
		if tok2, err2 := w.token(ctx); err2 == nil {
			endpoint = w.apiBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(tok2)
			return postJSON(ctx, w.client, endpoint, payload)
		}
	}
	return err
}

// wecomTokenInvalid sniffs the "platform error code" text postJSON produces
// for 40014 (invalid) / 42001 (expired) access_token.
func wecomTokenInvalid(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "42001") || strings.Contains(err.Error(), "40014"))
}

// ── Twilio（Basic auth + form-encoded Messages.json）────────────────

type twilioChannel struct {
	accountSID string
	authToken  string
	from, to   string
	apiBase    string
	client     *http.Client
}

func init() {
	Register("twilio", func(cfg map[string]string) (bellapi.Channel, error) {
		sid, err := mustCfg(cfg, "account_sid", "twilio")
		if err != nil {
			return nil, err
		}
		tok, err := mustCfg(cfg, "auth_token", "twilio")
		if err != nil {
			return nil, err
		}
		from, err := mustCfg(cfg, "from", "twilio")
		if err != nil {
			return nil, err
		}
		// `to` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's number over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://api.twilio.com"
		}
		return &twilioChannel{accountSID: sid, authToken: tok, from: from, to: cfg["to"], apiBase: base, client: c}, nil
	})
}

func (t *twilioChannel) Name() string { return "twilio" }
func (t *twilioChannel) RateLimit() (int, time.Duration) {
	return 30, time.Minute // 付费短信渠道，仅 critical 升级链使用
}

func (t *twilioChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(t.to, "to", "twilio"); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("To", t.to)
	form.Set("From", t.from)
	form.Set("Body", runeTruncate(msg.Title+"\n"+msg.Body, 1600)) // 单短信拼接上限内
	endpoint := t.apiBase + "/2010-04-01/Accounts/" + url.PathEscape(t.accountSID) + "/Messages.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(t.accountSID, t.authToken)
	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	return nil
}

// ── PagerDuty（Events API v2 enqueue）───────────────────────────────

type pagerdutyChannel struct {
	routingKey string
	apiBase    string
	client     *http.Client
}

func init() {
	Register("pagerduty", func(cfg map[string]string) (bellapi.Channel, error) {
		key, err := mustCfg(cfg, "routing_key", "pagerduty")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://events.pagerduty.com"
		}
		return &pagerdutyChannel{routingKey: key, apiBase: base, client: c}, nil
	})
}

func (p *pagerdutyChannel) Name() string { return "pagerduty" }
func (p *pagerdutyChannel) RateLimit() (int, time.Duration) {
	return 60, time.Minute
}

// pdSeverity: PagerDuty Events v2 accepts critical|error|warning|info —— 与
// Bell 同名，直传即可（未知值回落 error）。
func pdSeverity(sev string) string {
	switch sev {
	case bellapi.SeverityInfo, bellapi.SeverityWarning, bellapi.SeverityCritical:
		return sev
	default:
		return bellapi.SeverityError
	}
}

// Send triggers an incident, or — for a recovery — resolves the incident
// its dedup_key opened (PagerDuty pairs by dedup_key only, so a recovery
// that carries none has nothing to resolve and is a no-op here).
func (p *pagerdutyChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if msg.Resolved {
		if msg.DedupKey == "" {
			return nil
		}
		return postJSON(ctx, p.client, p.apiBase+"/v2/enqueue", map[string]any{
			"routing_key":  p.routingKey,
			"event_action": "resolve",
			"dedup_key":    msg.DedupKey,
		})
	}
	payload := map[string]any{
		"routing_key":  p.routingKey,
		"event_action": "trigger",
		"dedup_key":    msg.DedupKey,
		"payload": map[string]any{
			"summary":  runeTruncate(msg.Title+"\n"+msg.Body, 1024),
			"source":   "MiBeeBell",
			"severity": pdSeverity(msg.Severity),
		},
	}
	// 202 {"status":"success"}；错误经 HTTP 状态 + postJSON 信封双保险
	return postJSON(ctx, p.client, p.apiBase+"/v2/enqueue", payload)
}

// ── Opsgenie（GenieKey 头）──────────────────────────────────────────

type opsgenieChannel struct {
	apiKey  string
	apiBase string
	client  *http.Client
}

func init() {
	Register("opsgenie", func(cfg map[string]string) (bellapi.Channel, error) {
		key, err := mustCfg(cfg, "api_key", "opsgenie")
		if err != nil {
			return nil, err
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://api.opsgenie.com"
		}
		return &opsgenieChannel{apiKey: key, apiBase: base, client: c}, nil
	})
}

func (o *opsgenieChannel) Name() string { return "opsgenie" }
func (o *opsgenieChannel) RateLimit() (int, time.Duration) {
	return 60, time.Minute
}

// ogPriority: Opsgenie P1（最高）..P5。
func ogPriority(sev string) string {
	switch sev {
	case bellapi.SeverityCritical:
		return "P1"
	case bellapi.SeverityError:
		return "P2"
	case bellapi.SeverityWarning:
		return "P3"
	default:
		return "P4"
	}
}

// ogAliasMax is Opsgenie's alias length limit (characters).
const ogAliasMax = 512

// Send creates an alert keyed by alias = dedup key (repeats of an open
// alert de-duplicate onto it), or — for a recovery — closes the alert that
// alias identifies (no key = nothing to close, a no-op).
func (o *opsgenieChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	hdr := map[string]string{"Authorization": "GenieKey " + o.apiKey}
	alias := runeTruncate(msg.DedupKey, ogAliasMax)
	if msg.Resolved {
		if alias == "" {
			return nil
		}
		_, err := doPostJSON(ctx, o.client,
			o.apiBase+"/v2/alerts/"+url.PathEscape(alias)+"/close?identifierType=alias",
			map[string]any{"source": "MiBeeBell", "note": runeTruncate(msg.Title, 25000)}, hdr)
		return err
	}
	payload := map[string]any{
		"message":     runeTruncate(msg.Title, 130),
		"description": runeTruncate(msg.Body, 15000),
		"priority":    ogPriority(msg.Severity),
	}
	if alias != "" {
		payload["alias"] = alias
	}
	_, err := doPostJSON(ctx, o.client, o.apiBase+"/v2/alerts", payload, hdr)
	return err
}

// ── LINE Messaging API（push text）──────────────────────────────────

type lineChannel struct {
	token   string
	to      string
	apiBase string
	client  *http.Client
}

func init() {
	Register("line", func(cfg map[string]string) (bellapi.Channel, error) {
		token, err := mustCfg(cfg, "token", "line")
		if err != nil {
			return nil, err
		}
		// `to` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's user/group id over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://api.line.me"
		}
		return &lineChannel{token: token, to: cfg["to"], apiBase: base, client: c}, nil
	})
}

func (l *lineChannel) Name() string { return "line" }
func (l *lineChannel) RateLimit() (int, time.Duration) {
	return 60, time.Minute // 免费档 200 msg/s 远够，保守值
}

func (l *lineChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(l.to, "to", "line"); err != nil {
		return err
	}
	payload := map[string]any{
		"to": l.to,
		"messages": []map[string]any{
			{"type": "text", "text": runeTruncate(msg.Title+"\n"+msg.Body, 5000)},
		},
	}
	hdr := map[string]string{"Authorization": "Bearer " + l.token}
	_, err := doPostJSON(ctx, l.client, l.apiBase+"/v2/bot/message/push", payload, hdr)
	return err
}
