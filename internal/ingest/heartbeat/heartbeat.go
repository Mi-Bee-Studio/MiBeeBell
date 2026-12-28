// Package heartbeat serves POST /api/ingest/heartbeat/{token} — the beat
// endpoint of the dead man's switch (migration 005). A monitored source
// POSTs here on its normal cadence; silence is what triggers the alert.
//
//	POST /api/ingest/heartbeat/<token>   (empty body, no auth beyond the
//	                                    token itself — same model as the
//	                                    webhook ingest endpoint)
//	→ 200 {"status":"ok","source":"mibee-nvr","timeout_s":300,"recovered":false}
//	→ 404 unknown token · 405 non-POST · 429 rate limited
//
// A beat that recovers a previously alerted watch publishes the paired
// resolved event (same dedup key as the timeout) through the normal
// pipeline, so NotifyResolved rules complete the fault↔recovery pair.
package heartbeat

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/heartbeat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/httpx"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// TokenSource resolves an ingest token to its default source (satisfied
// by the shared *webhook.Registry — one credential, both endpoints).
type TokenSource interface {
	Source(token string) (string, bool)
}

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(ev *bellapi.Event)
}

// Heartbeats are tiny and cadence-driven (typically ≥30s apart); the
// limiter only guards runaway loops — 30 bursts / 1 per 2s sustained.
const (
	beatBurst  = 30
	beatPerSec = 0.5
)

type bucket struct {
	tokens float64
	last   time.Time
}

// Handler serves the beat endpoint (one per process; mounted in main).
type Handler struct {
	tokens TokenSource
	db     *store.DB
	bus    Publisher
	node   string
	now    func() time.Time

	mu      sync.Mutex
	limiter map[string]*bucket
	// hook observes beat state for SSE (optional).
	hook func(source, state string)
}

// New builds the beat Handler over the shared token registry.
func New(tokens TokenSource, db *store.DB, bus Publisher, node string) *Handler {
	return &Handler{tokens: tokens, db: db, bus: bus, node: node,
		now: time.Now, limiter: map[string]*bucket{}}
}

// WithHook registers a heartbeat state observer (ok|recovered events).
func (h *Handler) WithHook(fn func(source, state string)) *Handler {
	h.hook = fn
	return h
}

func (h *Handler) allow(key string) bool {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.limiter[key]
	if !ok {
		b = &bucket{tokens: beatBurst, last: now}
		h.limiter[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * beatPerSec
	if b.tokens > beatBurst {
		b.tokens = beatBurst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/ingest/heartbeat/"), "/")
	if token == "" {
		httpx.Error(w, http.StatusNotFound, "unknown_token", "ingest token not found")
		return
	}
	if _, ok := h.tokens.Source(token); !ok {
		httpx.Error(w, http.StatusNotFound, "unknown_token", "ingest token not found")
		return
	}
	if !h.allow(token) {
		w.Header().Set("Retry-After", "2")
		httpx.Error(w, http.StatusTooManyRequests, "rate_limited", "heartbeat rate limit exceeded")
		return
	}
	ctx := r.Context()
	// resolve token value → row (id + timeout). Beats are cadence-scaled
	// (minutes), so one indexed lookup per beat is fine.
	tok, err := h.db.GetIngestTokenByValue(ctx, token)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	recovered, err := h.db.TouchHeartbeat(ctx, tok.ID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	if h.hook != nil {
		if recovered {
			h.hook(tok.DefaultSource, "recovered")
		} else {
			h.hook(tok.DefaultSource, "ok")
		}
	}
	if recovered {
		watch, werr := h.db.GetHeartbeatWatch(ctx, tok.ID)
		if werr == nil && watch != nil {
			// Only confirm the recovered state when the paired resolved
			// event is actually enqueued; a refused publish restores the
			// alerted state so the source's next beat retries the all-clear
			// instead of losing it (#115).
			if !reliablePublish(h.bus, heartbeat.ResolvedEvent(*watch, h.now(), h.node)) {
				if rerr := h.db.SetHeartbeatState(ctx, tok.ID, store.HeartbeatAlerted); rerr != nil {
					httpx.Error(w, http.StatusInternalServerError, "db", rerr.Error())
					return
				}
				w.Header().Set("Retry-After", "2")
				httpx.Error(w, http.StatusServiceUnavailable, "busy", "event bus full, retry beat")
				return
			}
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"status": "ok", "source": tok.DefaultSource,
		"timeout_s": tok.HeartbeatTimeoutS, "recovered": recovered,
	})
}

// reliablePublish mirrors heartbeat.reliablePublish: the bounded bus's
// TryPublish reports refusal instead of evicting an older event.
func reliablePublish(p Publisher, ev *bellapi.Event) bool {
	if tp, ok := p.(interface{ TryPublish(*bellapi.Event) bool }); ok {
		return tp.TryPublish(ev)
	}
	p.Publish(ev)
	return true
}
