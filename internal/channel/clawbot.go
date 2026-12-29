package channel

// clawbot.go: EXPERIMENTAL WeChat ClawBot session channel (research
// 2026-12, the ClawBot/iLink reply-context model). Unlike every other
// channel this one cannot cold-start: the platform only lets a bot reply
// inside a window the user opens by messaging it first (24h, roughly ten
// replies per inbound message). The adapter contract forbids goroutines
// and store access, so the stateful half -- polling getupdates for inbound
// contexts -- lives in the core loop (internal/clawpoll, next to
// channelcheck); this file holds the two stateless pieces:
//
//   - the adapter: consume one reply slot from the injected session store,
//     send, refund the slot when the send fails;
//   - ClawPoller: the HTTP half the core loop drives.
//
// Deliberate limits (documented in docs/channels.md): private chat only,
// no groups, single binding per bot, and it is NOT an unattended channel --
// pair it with a real delivery channel (wecom_app, qqbot, ...) and treat
// it as a best-effort convenience echo.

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

// ClawDefaultQuota is the reply budget one inbound message grants when the
// event carries no fresher hint (platform rule of thumb).
const ClawDefaultQuota = 10

const (
	clawDefaultAPIBase  = "https://api.sgroup.qq.com"
	clawDefaultTokenURL = "https://api.bot.qq.com/app/getAppAccessToken" // #nosec G101 -- URL endpoint constant, not a credential
)

// clawSessionStore serves live reply contexts. Implemented by *store.DB and
// wired from main via SetClawSessions -- the same injection pattern as the
// SMTP quota limiter (SetMailQuota). nil (unwired) sends fail with a clear
// error; they never silently drop.
type clawSessionStore interface {
	ConsumeClawSession(ctx context.Context, appID, openid string, ttl time.Duration) (string, error)
	RefundClawSession(ctx context.Context, appID, openid string) error
}

var clawSessions clawSessionStore

// SetClawSessions wires the durable session backend (main wiring; tests
// inject fakes).
func SetClawSessions(s clawSessionStore) { clawSessions = s }

func init() {
	manifest := plugin.Manifest{
		Name:         "clawbot",
		Kind:         "channel",
		Version:      "0.1.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret"},
		Docs:         "docs/channels.md",
		Summary:      "实验性：ClawBot 微信会话通道（24h 回复窗口，需用户先发消息激活）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err) // init-time contract violation -- fail loudly, not silently
	}
	Register("clawbot", buildClawbot)
	RegisterRecipientKeys("clawbot", "openid")
}

// clawConfig is the parsed channel/poller configuration.
type clawConfig struct {
	appID    string
	secret   string
	apiBase  string
	tokenURL string
	client   *http.Client
}

// parseClawConfig validates the shared config surface.
func parseClawConfig(cfg map[string]string, typeName string) (*clawConfig, error) {
	appID, err := mustCfg(cfg, "app_id", typeName)
	if err != nil {
		return nil, err
	}
	secret, err := mustCfg(cfg, "secret", typeName)
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = clawDefaultAPIBase
	}
	// When the API base is overridden (tests, gateways), the token endpoint
	// follows it -- one override wires the whole bot (same rule as qqbot).
	tokenURL := strings.TrimSpace(cfg["token_url"])
	if tokenURL == "" {
		if apiBase != clawDefaultAPIBase {
			tokenURL = apiBase + "/app/getAppAccessToken"
		} else {
			tokenURL = clawDefaultTokenURL
		}
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel %s: proxy: %w", typeName, err)
	}
	return &clawConfig{appID: appID, secret: secret, apiBase: apiBase, tokenURL: tokenURL, client: client}, nil
}

// clawToken is the QQ-open-platform app access token cache (the same
// client-credentials flow the qqbot channel uses; mirrors wecomApp's).
type clawToken struct {
	mu     sync.Mutex
	cfg    *clawConfig
	token  string
	expiry time.Time
}

func newClawToken(cfg *clawConfig) *clawToken { return &clawToken{cfg: cfg} }

func (t *clawToken) fetchToken(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expiry) {
		return t.token, nil
	}
	raw, err := doPostJSON(ctx, t.cfg.client, t.cfg.tokenURL,
		map[string]string{"appId": t.cfg.appID, "clientSecret": t.cfg.secret}, nil)
	if err != nil {
		return "", fmt.Errorf("clawbot gettoken: %w", err)
	}
	var out struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"` // number OR quoted string
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("clawbot gettoken decode: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("clawbot gettoken: response carries no access_token")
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

func (t *clawToken) invalidate() {
	t.mu.Lock()
	t.token, t.expiry = "", time.Time{}
	t.mu.Unlock()
}

// clawbotChannel is the experimental session-bound adapter.
type clawbotChannel struct {
	cfg    *clawConfig
	openid string
	ttl    time.Duration
	tok    *clawToken
	mu     sync.Mutex
	seq    int
}

func buildClawbot(cfg map[string]string) (bellapi.Channel, error) {
	parsed, err := parseClawConfig(cfg, "clawbot")
	if err != nil {
		return nil, err
	}
	ttl := 24 * time.Hour // the platform reply window (research 2026-12)
	if raw := strings.TrimSpace(cfg["session_ttl_hours"]); raw != "" {
		h, err := strconv.Atoi(raw)
		if err != nil || h < 1 || h > 168 {
			return nil, fmt.Errorf("channel clawbot: session_ttl_hours must be an integer 1..168")
		}
		ttl = time.Duration(h) * time.Hour
	}
	return &clawbotChannel{
		cfg:    parsed,
		openid: cfg["openid"],
		ttl:    ttl,
		tok:    newClawToken(parsed),
	}, nil
}

func (c *clawbotChannel) Name() string { return "clawbot" }

func (c *clawbotChannel) RateLimit() (int, time.Duration) {
	return 10, time.Minute // quota-bound anyway; stay well under the platform ceiling
}

func (c *clawbotChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.openid, "openid", "clawbot"); err != nil {
		return err
	}
	if clawSessions == nil {
		return fmt.Errorf("http 400: clawbot: session store not wired")
	}
	contextToken, err := clawSessions.ConsumeClawSession(ctx, c.cfg.appID, c.openid, c.ttl)
	if err != nil {
		// No session / expired window / exhausted quota: all permanent --
		// retrying cannot reopen a window only the user can open.
		return fmt.Errorf("http 400: clawbot: %w", err)
	}
	if err := c.postMessage(ctx, msg, contextToken); err != nil {
		// quota must not burn on a failed send (the mail quota Refund rule)
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = clawSessions.RefundClawSession(rctx, c.cfg.appID, c.openid)
		return err
	}
	return nil
}

// postMessage sends one reply bound to the inbound context; an invalidated
// app token is refreshed and retried once (the wecom_app pattern).
func (c *clawbotChannel) postMessage(ctx context.Context, msg bellapi.RenderedMessage, contextToken string) error {
	tok, err := c.tok.fetchToken(ctx)
	if err != nil {
		return err
	}
	err = c.sendOnce(ctx, tok, msg, contextToken)
	if err != nil && strings.Contains(err.Error(), "err_code 100030") {
		c.tok.invalidate()
		if tok2, err2 := c.tok.fetchToken(ctx); err2 == nil {
			return c.sendOnce(ctx, tok2, msg, contextToken)
		}
	}
	return err
}

func (c *clawbotChannel) sendOnce(ctx context.Context, appToken string, msg bellapi.RenderedMessage, contextToken string) error {
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()
	inner, err := json.Marshal(map[string]string{"content": msg.Title + "\n" + msg.Body})
	if err != nil {
		return fmt.Errorf("clawbot: content marshal: %w", err)
	}
	payload := struct {
		MsgType      int    `json:"msg_type"`
		MsgSeq       int    `json:"msg_seq"`
		Content      string `json:"content"`
		ContextToken string `json:"context_token"`
	}{MsgType: 0, MsgSeq: seq, Content: string(inner), ContextToken: contextToken}
	raw, err := doPostJSON(ctx, c.cfg.client,
		c.cfg.apiBase+"/v2/users/"+url.PathEscape(c.openid)+"/messages",
		payload, map[string]string{"Authorization": "QQBot " + appToken})
	if err != nil {
		return err
	}
	// The platform reports rejections in-band (err_code) even with HTTP 200.
	var env struct {
		ErrCode int    `json:"err_code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &env) == nil && env.ErrCode != 0 {
		return fmt.Errorf("http 400: clawbot err_code %d: %.120s", env.ErrCode, env.Message)
	}
	return nil
}

// ClawInbound is one captured inbound event -- the reply context it opened.
type ClawInbound struct {
	EventID      string
	OpenID       string
	ContextToken string
	Content      string
	QuotaHint    int // fresh reply quota this inbound grants; 0 = ClawDefaultQuota
}

// ClawPoller drives one bot's inbound stream (getupdates) for the core
// session loop. It keeps only in-memory state (app token cache + event
// cursor); sessions persist in the store, so a restart re-processes at
// worst the current batch -- upserts are idempotent.
type ClawPoller struct {
	cfg    *clawConfig
	tok    *clawToken
	cursor string
}

// NewClawPoller builds the poller from a channel row's config.
func NewClawPoller(cfg map[string]string) (*ClawPoller, error) {
	parsed, err := parseClawConfig(cfg, "clawbot")
	if err != nil {
		return nil, err
	}
	return &ClawPoller{cfg: parsed, tok: newClawToken(parsed)}, nil
}

// AppID is the bot identity sessions are keyed by.
func (p *ClawPoller) AppID() string { return p.cfg.appID }

// PollInbound fetches one batch of inbound events. Wire contract is
// experimental (research 2026-12): POST {api_base}/v2/getupdates with
// {"cursor": ...} returning {"events":[{id, openid, context_token,
// content, quota}], "next_cursor"?}; errors ride the err_code envelope.
func (p *ClawPoller) PollInbound(ctx context.Context) ([]ClawInbound, error) {
	tok, err := p.tok.fetchToken(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := doPostJSON(ctx, p.cfg.client, p.cfg.apiBase+"/v2/getupdates",
		map[string]string{"cursor": p.cursor},
		map[string]string{"Authorization": "QQBot " + tok})
	if err != nil {
		return nil, err
	}
	var out struct {
		Events []struct {
			ID           string `json:"id"`
			OpenID       string `json:"openid"`
			ContextToken string `json:"context_token"`
			Content      string `json:"content"`
			Quota        int    `json:"quota"`
		} `json:"events"`
		NextCursor string `json:"next_cursor"`
		ErrCode    int    `json:"err_code"`
		Message    string `json:"message"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("clawbot getupdates decode: %w", err)
	}
	if out.ErrCode != 0 {
		return nil, fmt.Errorf("http 400: clawbot getupdates err_code %d: %.120s", out.ErrCode, out.Message)
	}
	events := make([]ClawInbound, 0, len(out.Events))
	for _, e := range out.Events {
		if e.OpenID == "" || e.ContextToken == "" {
			continue // malformed event -- nothing to arm a session with
		}
		events = append(events, ClawInbound{
			EventID: e.ID, OpenID: e.OpenID, ContextToken: e.ContextToken,
			Content: e.Content, QuotaHint: e.Quota,
		})
	}
	switch {
	case out.NextCursor != "":
		p.cursor = out.NextCursor
	case len(out.Events) > 0:
		p.cursor = out.Events[len(out.Events)-1].ID
	}
	return events, nil
}
