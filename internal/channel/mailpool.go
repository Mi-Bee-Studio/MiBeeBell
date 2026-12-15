package channel

// mailpool.go (#72): multi-mailbox outbound for the smtp channel — an
// account pool with per-mailbox calendar quotas (hour/day/month), a
// per-mailbox minimum send interval (群发间隔, ESP throttling protection)
// and a pool-wide per-recipient hourly cap (对同一收件人的发送频率).
// Quota state lives behind bellapi.QuotaLimiter (store-backed, injected via
// SetMailQuota) so counters survive restarts; a nil limiter (tests / not
// wired) means unlimited — the legacy single-mailbox path stays exactly as
// before.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MailLimits are one mailbox's calendar quotas. 0 = unlimited.
type MailLimits struct {
	Hour  int `json:"hour"`
	Day   int `json:"day"`
	Month int `json:"month"`
}

// MailAccount is one SMTP sender identity inside the pool.
type MailAccount struct {
	Host     string     `json:"host"`
	Port     string     `json:"port"`
	Username string     `json:"username"`
	Password string     `json:"password"`
	From     string     `json:"from"`
	Limits   MailLimits `json:"limits"`
	// MinIntervalSeconds: minimum seconds between two sends from this
	// mailbox (群发间隔). 0 = no gate.
	MinIntervalSeconds float64 `json:"min_interval_seconds"`
}

// mailQuota is the injected limiter; nil = unlimited (legacy behavior).
var mailQuota bellapi.QuotaLimiter

// SetMailQuota wires the durable quota backend (store implementation).
func SetMailQuota(l bellapi.QuotaLimiter) { mailQuota = l }

// mailPool owns the accounts, selection and the quota gates.
type mailPool struct {
	accounts    []MailAccount
	perRcptHour int // pool-wide per-recipient hourly cap; 0 = off
	rr          int // round-robin cursor
	send        smtpSendFn
}

// parseMailPool builds the pool from the flat channel config: either
// accounts_json (array of MailAccount) or the legacy single-mailbox fields.
func parseMailPool(cfg map[string]string) (*mailPool, error) {
	p := &mailPool{send: netSMTPSend}
	if raw := strings.TrimSpace(cfg["accounts_json"]); raw != "" {
		if err := json.Unmarshal([]byte(raw), &p.accounts); err != nil {
			return nil, fmt.Errorf("channel smtp: accounts_json: %w", err)
		}
		if len(p.accounts) == 0 {
			return nil, errors.New("channel smtp: accounts_json parses to an empty list")
		}
		for i := range p.accounts {
			a := &p.accounts[i]
			if a.Host == "" || a.From == "" {
				return nil, fmt.Errorf("channel smtp: account %d needs host and from", i)
			}
			if a.Port == "" {
				a.Port = "25"
			}
		}
	} else {
		host, err := mustCfg(cfg, "host", "smtp")
		if err != nil {
			return nil, err
		}
		from, err := mustCfg(cfg, "from", "smtp")
		if err != nil {
			return nil, err
		}
		port := cfg["port"]
		if port == "" {
			port = "25"
		}
		p.accounts = []MailAccount{{
			Host: host, Port: port, Username: cfg["username"], Password: cfg["password"], From: from,
		}}
	}
	if v := strings.TrimSpace(cfg["per_recipient_per_hour"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("channel smtp: per_recipient_per_hour must be a non-negative integer, got %q", v)
		}
		p.perRcptHour = n
	}
	return p, nil
}

// deliver picks an account (round-robin, skipping capped / in-interval
// mailboxes) and sends. On success the quota counters keep their reserve
// and the account's min-interval stamp is set; on failure the reserve is
// refunded (quota must not burn on errors) and the next account takes over.
func (p *mailPool) deliver(now time.Time, to []string, subject, body string) error {
	if len(to) == 0 {
		return errors.New("smtp: no recipients")
	}
	to, err := p.gateRecipients(now, to)
	if err != nil {
		return err
	}
	refundAll := func(idx int) {
		if mailQuota == nil {
			return
		}
		_ = mailQuota.Refund(accountKey(idx), "hour", now)
		_ = mailQuota.Refund(accountKey(idx), "day", now)
		_ = mailQuota.Refund(accountKey(idx), "month", now)
		for _, r := range to {
			_ = mailQuota.Refund("rcpt:"+r, "hour", now)
		}
	}

	n := len(p.accounts)
	var lastErr error
	for i := 0; i < n; i++ {
		idx := (p.rr + i) % n
		a := p.accounts[idx]
		if !p.accountOpen(a, idx, now) {
			continue
		}
		mail := buildMail(a.From, to, subject, body)
		if err := p.send(a.Host+":"+a.Port, a.Username, a.Password, a.From, to, mail); err != nil {
			lastErr = err
			slog.Warn("smtp: account send failed, trying next", "account", idx, "err", err)
			refundAll(idx)
			continue
		}
		if mailQuota != nil {
			if serr := mailQuota.Stamp("acct-last:"+strconv.Itoa(idx), now); serr != nil {
				slog.Warn("smtp: min-interval stamp failed", "err", serr)
			}
		}
		p.rr = (idx + 1) % n
		return nil
	}
	if lastErr != nil {
		return lastErr // every account tried; report the last transport error
	}
	return errors.New("smtp: all accounts are quota-capped or inside their min_interval")
}

// gateRecipients applies the pool-wide per-recipient hourly cap: capped
// recipients are dropped from THIS send (the rest still go out); all capped
// → error. Limiter failures fail open (never lose mail to an infra hiccup).
func (p *mailPool) gateRecipients(now time.Time, to []string) ([]string, error) {
	if mailQuota == nil || p.perRcptHour <= 0 {
		return to, nil
	}
	var kept []string
	for _, r := range to {
		ok, err := mailQuota.Allow("rcpt:"+r, "hour", p.perRcptHour, now)
		if err != nil {
			slog.Warn("smtp: quota limiter unavailable, failing open for recipient", "to", r, "err", err)
			kept = append(kept, r)
			continue
		}
		if !ok {
			slog.Warn("smtp: recipient hit the hourly cap, skipping this send", "to", r, "cap", p.perRcptHour)
			continue
		}
		kept = append(kept, r)
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("smtp: every recipient hit the per-recipient cap (%d/hour)", p.perRcptHour)
	}
	return kept, nil
}

// accountOpen checks the calendar quotas and the min-interval gate.
func (p *mailPool) accountOpen(a MailAccount, idx int, now time.Time) bool {
	if mailQuota == nil {
		return true
	}
	key := accountKey(idx)
	for _, b := range []struct {
		name  string
		limit int
	}{{"hour", a.Limits.Hour}, {"day", a.Limits.Day}, {"month", a.Limits.Month}} {
		ok, err := mailQuota.Allow(key, b.name, b.limit, now)
		if err != nil {
			slog.Warn("smtp: quota check failed, failing open", "account", idx, "bucket", b.name, "err", err)
			continue
		}
		if !ok {
			slog.Warn("smtp: account quota reached, skipping", "account", idx, "bucket", b.name)
			return false
		}
	}
	if a.MinIntervalSeconds > 0 {
		prev, err := mailQuota.LastStamp("acct-last:" + strconv.Itoa(idx))
		if err != nil {
			slog.Warn("smtp: stamp read failed, ignoring min_interval", "err", err)
			return true
		}
		if !prev.IsZero() && now.Sub(prev) < time.Duration(a.MinIntervalSeconds*float64(time.Second)) {
			return false
		}
	}
	return true
}

func accountKey(idx int) string { return "acct:" + strconv.Itoa(idx) }

// buildMail renders the RFC 5322 message (HTML body like the legacy path).
func buildMail(from string, to []string, subject, body string) []byte {
	return []byte(fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n%s",
		from, strings.Join(to, ","), subject, body))
}
