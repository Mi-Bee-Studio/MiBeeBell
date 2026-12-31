package channel

// clawbot.go: EXPERIMENTAL WeChat ClawBot channel (iLink Bot protocol).
// The bot only replies inside a window the user opens by messaging it first
// (24h, roughly ten replies per inbound message) and only with the
// context_token carried by that inbound message. The adapter contract forbids
// goroutines and store access, so the stateful half -- long-polling
// /ilink/bot/getupdates for inbound contexts -- lives in the core loop
// (internal/clawpoll, next to channelcheck); this file holds the two
// stateless pieces:
//
//   - the adapter: consume one reply slot from the injected session store,
//     POST /ilink/bot/sendmessage with the inbound context_token, refund the
//     slot when the send fails (and never retry the -2 burst throttle);
//   - ClawPoller: the getupdates half the core loop drives, returning the
//     refreshed cursor for the caller to persist.
//
// Deliberate limits (documented in docs/channels.md): private chat only, no
// groups, single binding per bot, and it is NOT an unattended channel -- pair
// it with a real delivery channel (wecom_app, qqbot, ...) and treat it as a
// best-effort convenience echo.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ClawDefaultQuota is the reply budget one inbound message grants when the
// event carries no fresher hint (platform rule of thumb).
const ClawDefaultQuota = 10

const (
	// clawDefaultBaseURL is both the fixed QR login origin and the default
	// business API base (the confirmed login may return a different baseurl).
	clawDefaultBaseURL  = "https://ilinkai.weixin.qq.com"
	clawChannelVersion  = "3.0.0" // server requires 3.x.x
	clawBotAgent        = "MiBeeBell/0.4.0"
	clawClientVersion   = 0x030000 // 3.0.0 encoded as 0x00MMNNPP -> 196608
	clawLongPollTimeout = 45 * time.Second
)

// ErrClawSessionPaused reports the iLink -14 account pause: ret or errcode
// -14 means the account session is paused for an hour; callers must stop
// polling that bot until the pause window expires.
var ErrClawSessionPaused = errors.New("clawbot: account session paused (-14)")

// clawSessionStore serves live reply contexts. Implemented by *store.DB and
// wired from main via SetClawSessions. nil (unwired) sends fail with a clear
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
		Version:      "0.2.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"bot_token"},
		Docs:         "docs/channels.md",
		Summary:      "实验性：微信 ClawBot（iLink 协议，扫码绑定，24h 回复窗口，需用户先发消息激活）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err) // init-time contract violation -- fail loudly, not silently
	}
	Register("clawbot", buildClawbot)
	RegisterRecipientKeys("clawbot", "openid")
}

// clawConfig is the parsed channel/poller configuration.
type clawConfig struct {
	botToken string
	botID    string // session/cursor identity: ilink_bot_id, else token fingerprint
	apiBase  string // business API base (baseurl, falling back to api_base / official)
	openid   string
	ttl      time.Duration
	client   *http.Client // normal requests (sendmessage)
	poll     *http.Client // long-poll console (getupdates)
}

// clawBotID returns the bot identity sessions and cursors are keyed by.
// The QR-confirmed ilink_bot_id wins; without it a short token fingerprint
// keeps several bots on one host from sharing each other's reply windows
// without ever putting the token itself into a key or log line.
func clawBotID(cfg map[string]string) string {
	if id := strings.TrimSpace(cfg["ilink_bot_id"]); id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(cfg["bot_token"]))
	return "tok-" + hex.EncodeToString(sum[:8])
}

// parseClawConfig validates the shared config surface.
func parseClawConfig(cfg map[string]string) (*clawConfig, error) {
	botToken, err := mustCfg(cfg, "bot_token", "clawbot")
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimRight(strings.TrimSpace(cfg["baseurl"]), "/")
	if apiBase == "" {
		// api_base overrides the login origin for tests/gateways; when no
		// explicit business base is set, the business calls follow it too.
		apiBase = strings.TrimRight(strings.TrimSpace(cfg["api_base"]), "/")
	}
	if apiBase == "" {
		apiBase = clawDefaultBaseURL
	}
	ttl := 24 * time.Hour
	if raw := strings.TrimSpace(cfg["session_ttl_hours"]); raw != "" {
		h, err := strconv.Atoi(raw)
		if err != nil || h < 1 || h > 168 {
			return nil, fmt.Errorf("channel clawbot: session_ttl_hours must be an integer 1..168")
		}
		ttl = time.Duration(h) * time.Hour
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel clawbot: proxy: %w", err)
	}
	poll := *client
	poll.Timeout = clawLongPollTimeout
	return &clawConfig{
		botToken: botToken,
		botID:    clawBotID(cfg),
		apiBase:  apiBase,
		openid:   strings.TrimSpace(cfg["openid"]),
		ttl:      ttl,
		client:   client,
		poll:     &poll,
	}, nil
}

// clawCommonHeaders are the app headers carried by every iLink request.
func clawCommonHeaders() map[string]string {
	return map[string]string{
		"iLink-App-Id":            "bot",
		"iLink-App-ClientVersion": strconv.Itoa(clawClientVersion),
	}
}

// clawRandomUIN returns base64(decimal(random uint32)): the anti-replay
// header iLink expects on JSON POST calls (auth and QR code fetches).
func clawRandomUIN() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		n := binary.BigEndian.Uint32(b[:])
		return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(n), 10)))
	}
	// Practically unreachable fallback (crypto/rand failed): a 9-digit tail of
	// the nanosecond timestamp, which is still a valid decimal uint32.
	s := strconv.FormatInt(time.Now().UnixNano(), 10)
	if len(s) > 9 {
		s = s[len(s)-9:]
	}
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// clawBotHeaders are the authenticated JSON POST headers (bot API + QR fetch
// before a token exists).
func clawBotHeaders(token string) map[string]string {
	h := clawCommonHeaders()
	h["Content-Type"] = "application/json"
	h["AuthorizationType"] = "ilink_bot_token"
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	h["X-WECHAT-UIN"] = clawRandomUIN()
	return h
}

// clawBaseInfo is the metadata block every Bot API request carries.
func clawBaseInfo() map[string]string {
	return map[string]string{
		"channel_version": clawChannelVersion,
		"bot_agent":       clawBotAgent,
	}
}

// clawbotChannel is the session-bound adapter.
type clawbotChannel struct {
	cfg *clawConfig
}

func buildClawbot(cfg map[string]string) (bellapi.Channel, error) {
	parsed, err := parseClawConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &clawbotChannel{cfg: parsed}, nil
}

func (c *clawbotChannel) Name() string { return "clawbot" }

func (c *clawbotChannel) RateLimit() (int, time.Duration) {
	return 10, time.Minute // quota-bound anyway; stay well under the platform ceiling
}

func (c *clawbotChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(c.cfg.openid, "openid", "clawbot"); err != nil {
		return err
	}
	if clawSessions == nil {
		return fmt.Errorf("http 400: clawbot: session store not wired")
	}
	contextToken, err := clawSessions.ConsumeClawSession(ctx, c.cfg.botID, c.cfg.openid, c.cfg.ttl)
	if err != nil {
		// No session / expired window / exhausted quota: all permanent --
		// retrying cannot reopen a window only the user can open.
		return fmt.Errorf("http 400: clawbot: %w", err)
	}
	if err := c.postMessage(ctx, msg, contextToken); err != nil {
		// quota must not burn on a failed send (the mail quota Refund rule)
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = clawSessions.RefundClawSession(rctx, c.cfg.botID, c.cfg.openid)
		return err
	}
	return nil
}

// clawOutboundMessage is the iLink msg payload for sendMessage.
type clawOutboundMessage struct {
	FromUserID   string            `json:"from_user_id"`
	ToUserID     string            `json:"to_user_id"`
	ClientID     string            `json:"client_id"`
	MessageType  int               `json:"message_type"`
	MessageState int               `json:"message_state"`
	ContextToken string            `json:"context_token,omitempty"`
	ItemList     []clawMessageItem `json:"item_list"`
}

// postMessage sends one reply bound to the inbound context. The -2
// "prepare failed" burst throttle is never retried: each attempt during the
// penalty window makes the throttle worse, so it maps to a permanent error.
func (c *clawbotChannel) postMessage(ctx context.Context, msg bellapi.RenderedMessage, contextToken string) error {
	payload := map[string]any{
		"msg": clawOutboundMessage{
			FromUserID:   "",
			ToUserID:     c.cfg.openid,
			ClientID:     uuid.NewString(),
			MessageType:  2, // BOT
			MessageState: 2, // FINISH
			ContextToken: contextToken,
			ItemList: []clawMessageItem{{
				Type:     1, // TEXT
				TextItem: &clawTextItem{Text: msg.Title + "\n\n" + msg.Body},
			}},
		},
		"base_info": clawBaseInfo(),
	}
	raw, err := doPostJSON(ctx, c.cfg.client, c.cfg.apiBase+"/ilink/bot/sendmessage",
		payload, clawBotHeaders(c.cfg.botToken))
	if err != nil {
		return fmt.Errorf("clawbot sendmessage: %w", err)
	}
	// sendMessage reports rejections in-band even with HTTP 200; a missing
	// ret is treated as success (protocol: "缺少 ret 不触发该检查").
	var out struct {
		Ret    *int   `json:"ret"`
		ErrMsg string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("clawbot sendmessage decode: %w", err)
	}
	ret := 0
	if out.Ret != nil {
		ret = *out.Ret
	}
	// The -2 "prepare failed" burst throttle is reported with ret -2 or
	// sometimes just via errmsg; it is never retried.
	if ret == -2 || strings.Contains(out.ErrMsg, "prepare failed") {
		return fmt.Errorf("http 400: clawbot send throttled (ret=%d): %.120s", ret, out.ErrMsg)
	}
	if out.Ret == nil || ret == 0 {
		return nil
	}
	if ret == -14 {
		return fmt.Errorf("http 400: %w: %.120s", ErrClawSessionPaused, out.ErrMsg)
	}
	// Every other rejection (bad context token, rejected content, ...) is
	// permanent: retrying cannot fix it.
	return fmt.Errorf("http 400: clawbot sendmessage ret=%d: %.120s", ret, out.ErrMsg)
}

// ClawInbound is one captured inbound event -- the reply context it opened.
type ClawInbound struct {
	EventID      string
	OpenID       string
	ContextToken string
	Content      string
	QuotaHint    int // fresh reply quota this inbound grants; 0 = ClawDefaultQuota
}

// clawTextItem is the item payload for text messages.
type clawTextItem struct {
	Text string `json:"text"`
}

// clawMessageItem is one item in a WeixinMessage item_list.
type clawMessageItem struct {
	Type     int           `json:"type"`
	TextItem *clawTextItem `json:"text_item,omitempty"`
}

// clawMessage is an inbound WeixinMessage. The id fields are uint64 on the
// wire and may exceed 2^53, so they decode into json.Number to stay lossless.
type clawMessage struct {
	MsgID        json.Number       `json:"msg_id"`
	MessageID    json.Number       `json:"message_id"`
	SvrID        json.Number       `json:"svr_id"`
	FromUserID   string            `json:"from_user_id"`
	ToUserID     string            `json:"to_user_id"`
	GroupID      string            `json:"group_id"`
	ContextToken string            `json:"context_token"`
	MessageType  int               `json:"message_type"`
	MessageState int               `json:"message_state"`
	ItemList     []clawMessageItem `json:"item_list"`
}

func (m clawMessage) eventID() string {
	for _, n := range []json.Number{m.MsgID, m.MessageID, m.SvrID} {
		if s := strings.TrimSpace(n.String()); s != "" {
			return s
		}
	}
	return ""
}

// ClawPoller drives one bot's inbound stream (/ilink/bot/getupdates) for the
// core session loop. The cursor is owned by the caller: SetCursor seeds it
// from durable storage before each poll and Cursor returns the refreshed
// get_updates_buf to persist, so a restart never skips an unread window.
type ClawPoller struct {
	cfg    *clawConfig
	cursor string
}

// NewClawPoller builds the poller from a channel row's config.
func NewClawPoller(cfg map[string]string) (*ClawPoller, error) {
	parsed, err := parseClawConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &ClawPoller{cfg: parsed}, nil
}

// BotID is the bot identity sessions/cursors are keyed by.
func (p *ClawPoller) BotID() string { return p.cfg.botID }

// SetCursor seeds the get_updates_buf for the next poll (from durable storage).
func (p *ClawPoller) SetCursor(cursor string) { p.cursor = cursor }

// Cursor returns the latest non-empty get_updates_buf received from the server.
func (p *ClawPoller) Cursor() string { return p.cursor }

// PollInbound fetches one batch of inbound messages via /ilink/bot/getupdates.
// It returns ErrClawSessionPaused when either ret or errcode is -14. The
// cursor only advances when the response carries a non-empty get_updates_buf.
func (p *ClawPoller) PollInbound(ctx context.Context) ([]ClawInbound, error) {
	payload := map[string]any{
		"get_updates_buf": p.cursor,
		"base_info":       clawBaseInfo(),
	}
	raw, err := doPostJSON(ctx, p.cfg.poll, p.cfg.apiBase+"/ilink/bot/getupdates",
		payload, clawBotHeaders(p.cfg.botToken))
	if err != nil {
		return nil, fmt.Errorf("clawbot getupdates: %w", err)
	}
	var out struct {
		Ret           *int          `json:"ret"`
		ErrCode       *int          `json:"errcode"`
		ErrMsg        string        `json:"errmsg"`
		Msgs          []clawMessage `json:"msgs"`
		GetUpdatesBuf string        `json:"get_updates_buf"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("clawbot getupdates decode: %w", err)
	}
	ret, errcode := 0, 0
	if out.Ret != nil {
		ret = *out.Ret
	}
	if out.ErrCode != nil {
		errcode = *out.ErrCode
	}
	if ret == -14 || errcode == -14 {
		return nil, fmt.Errorf("%w: ret=%d errcode=%d: %.120s", ErrClawSessionPaused, ret, errcode, out.ErrMsg)
	}
	if ret != 0 || errcode != 0 {
		return nil, fmt.Errorf("http 400: clawbot getupdates ret=%d errcode=%d: %.120s", ret, errcode, out.ErrMsg)
	}
	events := make([]ClawInbound, 0, len(out.Msgs))
	for _, m := range out.Msgs {
		if m.GroupID != "" {
			continue // private chat only; group messages cannot arm a reply window
		}
		if m.MessageType == 2 {
			continue // the bot's own outbound echo
		}
		if m.MessageState == 1 {
			continue // still generating; wait for the finished message
		}
		if m.FromUserID == "" || m.ContextToken == "" {
			continue // malformed message -- nothing to arm a session with
		}
		var text strings.Builder
		for _, it := range m.ItemList {
			if it.Type == 1 && it.TextItem != nil {
				text.WriteString(it.TextItem.Text)
			}
		}
		content := text.String()
		if content == "" {
			continue // no text item -- malformed for a reply-window trigger
		}
		events = append(events, ClawInbound{
			EventID:      m.eventID(),
			OpenID:       m.FromUserID,
			ContextToken: m.ContextToken,
			Content:      content,
		})
	}
	if out.GetUpdatesBuf != "" {
		p.cursor = out.GetUpdatesBuf
	}
	return events, nil
}
