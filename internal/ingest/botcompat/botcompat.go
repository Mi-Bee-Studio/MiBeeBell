// Package botcompat holds the shared plumbing for the compat robot ingest
// routes (#86): feishu-bot / wecom-bot / dingtalk-bot accept the payload
// format that external systems natively send to those platforms' robot
// webhooks, so repointing an existing sender at MiBeeBell is a URL swap.
// Each platform protocol lives in its own package (feishubot / wecombot /
// dingtalkbot); this package carries only what all three share.
package botcompat

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/httpx"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

// EntrySource resolves an ingest token to its entry (source + optional bot
// secret); satisfied by *webhook.Registry.
type EntrySource interface {
	Entry(token string) (source string, botSecret string, ok bool)
}

// Limiter is the per-token rate limiter contract (webhook.Registry style:
// callers wrap their own concrete limiter and pass Allow through).
type Limiter interface {
	Allow(token string, now time.Time) bool
}

// MaxBodyBytes caps compat payloads — robot messages are small; a larger
// body is either abuse or a misrouted binary upload.
const MaxBodyBytes = 1 << 20

// PayloadError is a payload-level rejection that must be answered in the
// platform's own envelope: Code carries the platform's error code (feishu
// 9xxxx / wecom-dingtalk errcode) and the caller mirrors the platform's
// response shape so existing senders' error handling keeps working.
type PayloadError struct {
	Code    int
	Message string
}

func (e *PayloadError) Error() string { return e.Message }

// Mount holds what every compat handler needs; platform packages embed it.
type Mount struct {
	Entries EntrySource
	Bus     Publisher
	Node    string
	Limit   Limiter
	Now     func() time.Time
}

// Token segments the path into the entry token (compat routes are mounted
// at /api/ingest/<kind>/<token>).
func (m *Mount) Token(w http.ResponseWriter, r *http.Request, kind string) (string, bool) {
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/ingest/"+kind+"/"), "/")
	if token == "" || strings.ContainsAny(token, "/?#") {
		httpx.Error(w, http.StatusNotFound, "not_found", "expected /api/ingest/"+kind+"/{token}")
		return "", false
	}
	return token, true
}

// Gate runs the common pre-checks: method, token lookup, rate limit. It
// writes the Bell-style error envelope on failure (compat routes use it
// only for transport-level problems; payload-level errors answer in the
// platform envelope so existing senders' error handling keeps working).
func (m *Mount) Gate(w http.ResponseWriter, r *http.Request, kind string) (token string, ok bool) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return "", false
	}
	token, ok = m.Token(w, r, kind)
	if !ok {
		return "", false
	}
	source, _, known := m.Entries.Entry(token)
	if !known {
		httpx.Error(w, http.StatusNotFound, "unknown_token", "ingest token not found")
		return "", false
	}
	if m.Limit != nil && !m.Limit.Allow(token, m.Now()) {
		w.Header().Set("Retry-After", "1")
		httpx.Error(w, http.StatusTooManyRequests, "rate_limited",
			"ingest rate limit exceeded (burst 120, sustained 5/s per token)")
		return "", false
	}
	_ = source
	return token, true
}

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

// NewEvent assembles the published event with the fields all three compat
// routes share (severity defaults to warning — same default as the webhook
// ingest; there is no severity signal in robot payloads).
func (m *Mount) NewEvent(source, eventType, title, body string, tags map[string]string, raw string) *bellapi.Event {
	now := m.Now()
	if tags == nil {
		tags = map[string]string{}
	}
	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    source,
		Type:      eventType,
		Severity:  bellapi.SeverityWarning,
		Title:     title,
		Body:      body,
		Tags:      tags,
		Node:      m.Node,
		FiredAt:   now,
		CreatedAt: now,
		RawJSON:   raw,
	}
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

// FixedLimiter adapts the package limiter to the Limiter interface for
// handlers that do not bring their own.
type fixedLimiter struct{ l *limiter }

func (f fixedLimiter) Allow(token string, now time.Time) bool { return f.l.Allow(token, now) }

// NewLimiter returns the default per-token limiter (burst 120, 5/s).
func NewLimiter() Limiter { return fixedLimiter{l: &limiter{m: map[string]*tokenBucket{}}} }
