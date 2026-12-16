package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── Bark（iOS 推送；官方 api.day.app 或自建 server）──────────────────

type barkChannel struct {
	key    string
	server string
	sound  string
	group  string
	client *http.Client
}

func init() {
	Register("bark", func(cfg map[string]string) (bellapi.Channel, error) {
		// `key` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's device key over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		server := cfg["server"]
		if server == "" {
			server = "https://api.day.app"
		}
		group := cfg["group"]
		if group == "" {
			group = "MiBeeBell"
		}
		return &barkChannel{key: cfg["key"], server: server, sound: cfg["sound"], group: group, client: c}, nil
	})
}

func (b *barkChannel) Name() string { return "bark" }
func (b *barkChannel) RateLimit() (int, time.Duration) {
	return 20, time.Minute // 官方无公布硬限；自建不受限，取保守值
}

func (b *barkChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(b.key, "key", "bark"); err != nil {
		return err
	}
	payload := map[string]any{
		"device_key": b.key,
		"title":      msg.Title,
		"body":       msg.Body,
		"group":      b.group,
	}
	if b.sound != "" {
		payload["sound"] = b.sound
	}
	if msg.Severity == bellapi.SeverityCritical && !msg.Resolved {
		payload["level"] = "timeSensitive" // critical 穿透专注模式（恢复不穿透）
	}
	// Bark 的成功信封是 code==200，与 postJSON 的“非零 code 即错”不兼容，自判。
	raw, err := doPostJSON(ctx, b.client, b.server+"/push", payload, nil)
	if err != nil {
		return err
	}
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Code != 0 && envelope.Code != 200 {
		return fmt.Errorf("bark: code %d: %s", envelope.Code, envelope.Message)
	}
	return nil
}

// ── ntfy（ntfy.sh 或自建；JSON 发布打到根路径）───────────────────────

type ntfyChannel struct {
	topic  string
	server string
	token  string
	client *http.Client
}

func init() {
	Register("ntfy", func(cfg map[string]string) (bellapi.Channel, error) {
		// `topic` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's topic over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		server := cfg["server"]
		if server == "" {
			server = "https://ntfy.sh"
		}
		return &ntfyChannel{topic: cfg["topic"], server: server, token: cfg["token"], client: c}, nil
	})
}

func (n *ntfyChannel) Name() string { return "ntfy" }
func (n *ntfyChannel) RateLimit() (int, time.Duration) {
	// ntfy.sh 访客限速默认 burst 60、5s 回补 1 个（持续 12/min）；自建不受限
	return 12, time.Minute
}

func ntfyPriority(sev string) int {
	switch sev {
	case bellapi.SeverityCritical:
		return 5 // urgent
	case bellapi.SeverityError:
		return 4 // high
	default:
		return 3 // default
	}
}

func (n *ntfyChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(n.topic, "topic", "ntfy"); err != nil {
		return err
	}
	payload := map[string]any{
		"topic":    n.topic,
		"title":    msg.Title,
		"message":  msg.Body,
		"priority": ntfyPriority(msg.Severity),
	}
	switch {
	case msg.Resolved: // 恢复：默认优先级 + ✅，无论原告警多严重
		payload["priority"] = 3
		payload["tags"] = []string{"white_check_mark"}
	case msg.Severity == bellapi.SeverityCritical, msg.Severity == bellapi.SeverityError:
		payload["tags"] = []string{"rotating_light"}
	case msg.Severity == bellapi.SeverityWarning:
		payload["tags"] = []string{"warning"}
	default:
		payload["tags"] = []string{"information_source"}
	}
	var hdr map[string]string
	if n.token != "" {
		hdr = map[string]string{"Authorization": "Bearer " + n.token}
	}
	// ntfy 错误信封用 http 字段、成功无 code 字段 —— HTTP 状态检查足够，不走通用信封。
	_, err := doPostJSON(ctx, n.client, n.server+"/", payload, hdr)
	return err
}

// ── Pushover（form-encoded messages.json）────────────────────────────

type pushoverChannel struct {
	token   string
	user    string
	apiBase string
	sound   string
	client  *http.Client
}

func init() {
	Register("pushover", func(cfg map[string]string) (bellapi.Channel, error) {
		token, err := mustCfg(cfg, "token", "pushover")
		if err != nil {
			return nil, err
		}
		// `user` is recipient-optional (see mustRecipient) — per-person
		// subscriptions lay the subscriber's user key over it.
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		base := cfg["api_base"]
		if base == "" {
			base = "https://api.pushover.net/1/messages.json"
		}
		return &pushoverChannel{token: token, user: cfg["user"], apiBase: base, sound: cfg["sound"], client: c}, nil
	})
}

func (p *pushoverChannel) Name() string { return "pushover" }
func (p *pushoverChannel) RateLimit() (int, time.Duration) {
	return 60, time.Minute // 官方按月限额（10k/月），无消息级硬限
}

func pushoverPriority(sev string) int {
	switch sev {
	case bellapi.SeverityCritical:
		return 2 // emergency（需 retry/expire）
	case bellapi.SeverityError:
		return 1 // high
	case bellapi.SeverityInfo:
		return -1 // quiet
	default:
		return 0
	}
}

// runeTruncate cuts s to at most n runes（Pushover title 50 / message 1024 限制）.
func runeTruncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (p *pushoverChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(p.user, "user", "pushover"); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("token", p.token)
	form.Set("user", p.user)
	form.Set("title", runeTruncate(msg.Title, 50))
	form.Set("message", runeTruncate(msg.Body, 1024))
	if p.sound != "" {
		form.Set("sound", p.sound)
	}
	prio := pushoverPriority(msg.Severity)
	if msg.Resolved {
		prio = 0 // 恢复按普通优先级：绝不 emergency（需确认重推）
	}
	form.Set("priority", fmt.Sprint(prio))
	if prio == 2 { // emergency 级别 API 强制要求 retry/expire
		form.Set("retry", "60")
		form.Set("expire", "3600")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.apiBase, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	var envelope struct {
		Status int      `json:"status"`
		Errors []string `json:"errors"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Status != 1 {
		return fmt.Errorf("pushover: status %d: %s", envelope.Status, strings.Join(envelope.Errors, "; "))
	}
	return nil
}
