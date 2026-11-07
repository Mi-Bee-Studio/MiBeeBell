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
		target, err := mustCfg(cfg, "url", "webhook")
		if err != nil {
			return nil, err
		}
		if _, err := url.Parse(target); err != nil {
			return nil, fmt.Errorf("webhook url invalid: %w", err)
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

type smtpChannel struct {
	host     string
	port     string
	username string
	password string
	from     string
	to       []string
	send     smtpSendFn
}

func init() {
	Register("smtp", func(cfg map[string]string) (bellapi.Channel, error) {
		host, err := mustCfg(cfg, "host", "smtp")
		if err != nil {
			return nil, err
		}
		from, err := mustCfg(cfg, "from", "smtp")
		if err != nil {
			return nil, err
		}
		to := strings.FieldsFunc(cfg["to"], func(r rune) bool { return r == ',' || r == ' ' })
		if len(to) == 0 {
			return nil, fmt.Errorf("channel smtp: config key %q is required", "to")
		}
		port := cfg["port"]
		if port == "" {
			port = "25"
		}
		return &smtpChannel{host: host, port: port, username: cfg["username"], password: cfg["password"],
			from: from, to: to, send: netSMTPSend}, nil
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
	mail := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n%s",
		s.from, strings.Join(s.to, ","), msg.Title, body)
	return s.send(s.host+":"+s.port, s.username, s.password, s.from, s.to, []byte(mail))
}

// ── MiBeeScout 占位（v0.2 在线推送；v0.1 落库即达） ──────────────────

type scoutChannel struct{ name string }

func init() {
	Register("scout", func(cfg map[string]string) (bellapi.Channel, error) {
		name := cfg["name"]
		if name == "" {
			name = "scout"
		}
		return &scoutChannel{name: name}, nil
	})
}

func (s *scoutChannel) Name() string { return "scout" }
func (s *scoutChannel) RateLimit() (int, time.Duration) {
	return 1000, time.Minute
}

func (s *scoutChannel) Send(_ context.Context, _ bellapi.RenderedMessage) error {
	// v0.1: notifications land in the notifications table which the Scout
	// notification-center API (v0.2) serves; no push transport yet.
	return nil
}
