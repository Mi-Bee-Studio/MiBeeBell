package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── 通用 Webhook（国内外共用；可选 HMAC-SHA256 签名） ────────────────

type webhookChannel struct {
	target string
	secret string
	client *http.Client
}

func init() {
	Register("webhook", func(cfg map[string]string) (bellapi.Channel, error) {
		// `url` is recipient-optional (see mustRecipient): subscription
		// deliveries lay the subscriber's endpoint over it. Parse-validate
		// only when set — url.Parse("") is vacuously valid.
		target := cfg["url"]
		if target != "" {
			if _, err := url.Parse(target); err != nil {
				return nil, fmt.Errorf("webhook url invalid: %w", err)
			}
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		return &webhookChannel{target: target, secret: cfg["secret"], client: c}, nil
	})
}

func (w *webhookChannel) Name() string { return "webhook" }
func (w *webhookChannel) RateLimit() (int, time.Duration) {
	return 10, time.Minute
}

func (w *webhookChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(w.target, "url", "webhook"); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"title":        msg.Title,
		"body":         msg.Body,
		"severity":     msg.Severity,
		"snapshot_url": msg.SnapshotURL,
		"lang":         msg.Lang,
		"event_id":     msg.EventID,
		"dedup_key":    msg.DedupKey,
		"resolved":     msg.Resolved,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "MiBeeBell/0.1")
	if w.secret != "" {
		mac := hmac.New(sha256.New, []byte(w.secret))
		mac.Write(body)
		req.Header.Set("X-MiBeeBell-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	return nil
}

// ── SMTP ──────────────────────────────────────────────────────────────

// smtpChannel delivers via the mail pool (#72): one mailbox (legacy config)
// or N mailboxes with per-mailbox quotas / min-interval / per-recipient caps.
type smtpChannel struct {
	pool *mailPool
	to   []string
}

func init() {
	Register("smtp", func(cfg map[string]string) (bellapi.Channel, error) {
		// `to` is OPTIONAL (2026-12-15, #72 follow-up): rule deliveries mail
		// the configured recipients, but a per-person-subscription channel
		// gets the subscriber's address laid over `to` at delivery time
		// (channel.ApplyOverrides) — forcing a value would push operators to
		// save a dummy address. An empty list is legal at build time; a send
		// with no recipients fails with an explicit "no recipients" error
		// (audit-visible), never silently.
		to := strings.FieldsFunc(cfg["to"], func(r rune) bool { return r == ',' || r == ' ' })
		// #72: the mailbox side is a pool — accounts_json (N mailboxes with
		// per-mailbox quotas / min-interval) or the legacy single-mailbox
		// fields (host/from/...), which parse to a one-account pool.
		pool, err := parseMailPool(cfg)
		if err != nil {
			return nil, err
		}
		return &smtpChannel{pool: pool, to: to}, nil
	})
}

func (s *smtpChannel) Name() string { return "smtp" }
func (s *smtpChannel) RateLimit() (int, time.Duration) {
	return 6, time.Minute
}

// bodyRenderer is wired by main (renderer HTML wrapper) to avoid a render
// import cycle; nil keeps a plain-text body.
var bodyRenderer func(bellapi.RenderedMessage) string

// SetBodyRenderer wires the HTML body renderer.
func SetBodyRenderer(f func(bellapi.RenderedMessage) string) { bodyRenderer = f }

func (s *smtpChannel) Send(_ context.Context, msg bellapi.RenderedMessage) error {
	body := msg.Title + "\n\n" + msg.Body
	if bodyRenderer != nil {
		body = bodyRenderer(msg)
	}
	return s.pool.deliver(time.Now(), s.to, msg.Title, body)
}

// ── reserved ecosystem channel: see scout_channel.go ───────────────────────────────────
