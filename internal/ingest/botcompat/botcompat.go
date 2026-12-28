// Package botcompat carries what the three IM-robot protocol decoders
// (feishubot / wecombot / dingtalkbot) share: the cross-package
// PayloadError, the title/body splitter and the per-token rate limiter the
// universal /hook entry plugs in. The former standalone -bot routes were
// folded into the hook's detection cascade.
package botcompat

import (
	"strings"
	"sync"
	"time"
)

// Limiter is the per-token rate limiter contract (webhook.Registry style:
// callers wrap their own concrete limiter and pass Allow through).
type Limiter interface {
	Allow(token string, now time.Time) bool
}

// PayloadError is a payload-level rejection that must be answered in the
// platform's own envelope: Code carries the platform's error code (feishu
// 9xxxx / wecom-dingtalk errcode) and the caller mirrors the platform's
// response shape so existing senders' error handling keeps working.
type PayloadError struct {
	Code    int
	Message string
}

func (e *PayloadError) Error() string { return e.Message }

// SplitTitleBody takes the first non-empty line as the title (truncated to
// 120 runes) and everything after it as the body; a single-line message
// keeps the whole text in both so no content is lost on render.
func SplitTitleBody(text string) (title, body string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		title = ln
		rest := strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		if rest == "" {
			body = title
		} else {
			body = rest
		}
		break
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120]) + "…"
	}
	return title, body
}

// limiter is a per-key token bucket set (same shape as the webhook
// ingest's limiter; keyed by the token value).
type limiter struct {
	mu sync.Mutex
	m  map[string]*tokenBucket
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

func (l *limiter) Allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.m[key]
	if !ok {
		b = &tokenBucket{tokens: 120, last: now}
		l.m[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * 5
	if b.tokens > 120 {
		b.tokens = 120
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// NewLimiter returns the default per-token limiter (burst 120, 5/s).
func NewLimiter() Limiter { return &limiter{m: map[string]*tokenBucket{}} }
