// Package dispatch owns delivery: per-channel queues with token-bucket
// pacing, exponential-backoff retries, delivery audit rows, and channel
// health tracking (degraded after 5 consecutive failures). Adapters stay
// dumb (docs/channels.md §3).
package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/render"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	maxAttempts    = 5
	healthFailMax  = 5
	defaultQueueSz = 256
)

// Rewriter optionally rewrites a rendered notification's text before it
// goes to a channel (AI style rewrite, ai-roadmap v0.2.x). It may only
// touch Title/Body — everything else (severity, snapshot, ids) carries
// over untouched, and ok=false means "send the original": a rewrite
// failure must never delay or drop a delivery.
type Rewriter interface {
	Rewrite(ctx context.Context, msg bellapi.RenderedMessage) (out bellapi.RenderedMessage, ok bool)
}

// Dispatcher fans notifications out to configured channels.
type Dispatcher struct {
	store    *store.DB
	logger   *slog.Logger
	renderer *render.Renderer
	rewriter Rewriter // optional AI text rewrite (nil = off)

	// OnEvent broadcasts to the SSE hub (may be nil in tests).
	OnEvent func(kind string, payload any)

	// ClaimGate + OnClaim wire the mesh (ADR-029): before delivering, the
	// gate reports whether this node may send for the dedup key; a grant
	// then publishes the claim lease to the peers. Both may be nil
	// (single-node mode).
	ClaimGate func(dedupKey string) bool
	OnClaim   func(dedupKey string)

	mu        sync.Mutex
	channels  map[string]bellapi.Channel // name → live instance
	health    map[string]int             // consecutive failures
	nextAllow map[string]time.Time       // token-bucket pacing floor
	queues    map[string]chan job
	retryBase time.Duration
	clock     func() time.Time
	queueSize int
	wg        sync.WaitGroup
}

type job struct {
	notification store.Notification
	channelName  string
	source       string
	sourceRef    string
	snapshotURL  string
	dedupCount   int
	dedupKey     string
	// spanCtx carries the pipeline trace (ADR-033): the delivery worker runs
	// on another goroutine, so the channel span attaches to the original
	// trace via a remote parent instead of context propagation. Zero value
	// = untraced (OTel off).
	spanCtx trace.SpanContext
}

// Config assembles the dispatcher.
type Config struct {
	Store     *store.DB
	Logger    *slog.Logger
	Renderer  *render.Renderer
	Rewriter  Rewriter // optional AI text rewrite (nil = off)
	OnEvent   func(kind string, payload any)
	ClaimGate func(dedupKey string) bool // mesh: may this node deliver?
	OnClaim   func(dedupKey string)      // mesh: publish the claim lease
	RetryBase time.Duration              // default 1s (tests use milliseconds)
	Clock     func() time.Time
	QueueSize int
}

// New builds the dispatcher; call Reload before it delivers anything.
func New(cfg Config) *Dispatcher {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.Renderer == nil {
		cfg.Renderer = &render.Renderer{}
	}
	retry := cfg.RetryBase
	if retry <= 0 {
		retry = time.Second
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	qs := cfg.QueueSize
	if qs <= 0 {
		qs = defaultQueueSz
	}
	return &Dispatcher{
		store: cfg.Store, logger: logger, renderer: cfg.Renderer, rewriter: cfg.Rewriter, OnEvent: cfg.OnEvent,
		ClaimGate: cfg.ClaimGate, OnClaim: cfg.OnClaim,
		channels: map[string]bellapi.Channel{}, health: map[string]int{},
		nextAllow: map[string]time.Time{}, queues: map[string]chan job{},
		retryBase: retry, clock: clock, queueSize: qs,
	}
}

// Reload (re)builds channel instances from enabled DB rows; starts one
// worker goroutine per channel. Existing workers drain on stop.
// SetRewriter wires the optional AI text rewrite after construction (the
// rewriter depends on AI providers, which are assembled later in main's
// startup order). Called once during startup, before any delivery.
func (d *Dispatcher) SetRewriter(rw Rewriter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rewriter = rw
}

func (d *Dispatcher) Reload(ctx context.Context) error {
	rows, err := d.store.ListEnabledChannels(ctx)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := map[string]bellapi.Channel{}
	for _, row := range rows {
		var cfgMap map[string]string
		if row.ConfigJSON != "" {
			if err := json.Unmarshal([]byte(row.ConfigJSON), &cfgMap); err != nil {
				d.logger.Warn("channel config not JSON, skipping", "name", row.Name, "err", err)
				continue
			}
		}
		ch, err := channel.Build(row.Type, cfgMap)
		if err != nil {
			d.logger.Warn("channel build failed, skipping", "name", row.Name, "type", row.Type, "err", err)
			continue
		}
		next[row.Name] = ch
		if _, running := d.queues[row.Name]; !running {
			q := make(chan job, d.queueSize)
			d.queues[row.Name] = q
			d.wg.Add(1)
			go d.worker(row.Name, q)
		}
	}
	// stop workers whose channels disappeared
	for name, q := range d.queues {
		if _, ok := next[name]; !ok {
			close(q)
			delete(d.queues, name)
		}
	}
	d.channels = next
	d.logger.Info("channels loaded", "count", len(next))
	return nil
}

// Notify enqueues a notification to the named channels (async, never
// blocks the pipeline; full queues record skipped audit rows).
func (d *Dispatcher) Notify(n *store.Notification, channelNames []string, ev *bellapi.Event) {
	d.NotifyWithContext(context.Background(), n, channelNames, ev)
}

// NotifyWithContext is Notify with a trace context: the pipeline span is
// carried into the async delivery workers so channel spans join the same
// trace as the gates that approved the notification.
func (d *Dispatcher) NotifyWithContext(ctx context.Context, n *store.Notification, channelNames []string, ev *bellapi.Event) {
	sc := trace.SpanContextFromContext(ctx)
	for _, name := range channelNames {
		j := job{notification: *n, channelName: name, spanCtx: sc}
		if ev != nil {
			j.source, j.sourceRef, j.snapshotURL, j.dedupCount, j.dedupKey = ev.Source, ev.SourceRef, ev.SnapshotURL, ev.DedupCount, ev.DedupKey
		}
		d.mu.Lock()
		_, known := d.channels[name]
		q := d.queues[name]
		d.mu.Unlock()
		if !known || q == nil {
			d.audit(&j, 0, 0, "skipped:unknown_channel", fmt.Errorf("channel %q not loaded", name))
			continue
		}
		select {
		case q <- j:
		default:
			d.audit(&j, 0, 0, "skipped:queue_full", fmt.Errorf("channel %q queue full", name))
		}
	}
}

// SetClaimGate wires the mesh claim protocol after construction (main
// starts the mesh before the dispatcher exists; nil gate = single node).
func (d *Dispatcher) SetClaimGate(gate func(dedupKey string) bool, claim func(dedupKey string)) {
	d.ClaimGate = gate
	d.OnClaim = claim
}

// Close stops all channel workers and waits for them to drain.
func (d *Dispatcher) Close() {
	d.mu.Lock()
	for name, q := range d.queues {
		close(q)
		delete(d.queues, name)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *Dispatcher) worker(name string, q chan job) {
	defer d.wg.Done()
	for j := range q {
		d.deliver(name, j)
	}
}

func (d *Dispatcher) deliver(name string, j job) {
	// one span per delivery (ADR-033), child of the pipeline trace via the
	// remote span context captured at enqueue time
	dctx := context.Background()
	if j.spanCtx.IsValid() {
		dctx = trace.ContextWithRemoteSpanContext(dctx, j.spanCtx)
	}
	dctx, span := otel.Tracer("mibee-bell/dispatch").Start(dctx, "bell.channel",
		trace.WithAttributes(
			attribute.String("bell.channel", name),
			attribute.String("bell.notification_id", j.notification.ID),
		))
	defer span.End()

	d.mu.Lock()
	ch := d.channels[name]
	d.mu.Unlock()
	if ch == nil {
		d.audit(&j, 0, 0, "skipped:unknown_channel", fmt.Errorf("channel %q vanished", name))
		span.SetAttributes(attribute.String("bell.channel.result", "skipped:unknown_channel"))
		return
	}

	// mesh claim gate (ADR-029 §2): a peer holding a fresh lease means it
	// is delivering; we stand down (duplicate suppression, not alert loss —
	// the peer has the event via multicast ingest too)
	if d.ClaimGate != nil && j.dedupKey != "" {
		if !d.ClaimGate(j.dedupKey) {
			d.audit(&j, 0, 0, "skipped:mesh_claim", fmt.Errorf("peer holds the claim for %s", j.dedupKey))
			span.SetAttributes(attribute.String("bell.channel.result", "skipped:mesh_claim"))
			return
		}
		if d.OnClaim != nil {
			d.OnClaim(j.dedupKey)
		}
	}

	msg := d.renderer.Render(j.notification.Lang, render.Input{
		Title:       stripRenderedTitle(j.notification.Title),
		Body:        j.notification.Body,
		Severity:    j.notification.Severity,
		Source:      j.source,
		SourceRef:   j.sourceRef,
		SnapshotURL: j.snapshotURL,
		DedupCount:  j.dedupCount,
		EventID:     j.notification.EventID,
		Escalated:   j.notification.Escalated,
	}, true)

	// optional AI style rewrite: text only, best-effort. The original
	// notification is already persisted — the rewrite layer can never
	// lose it; a rewrite failure sends the template text unchanged.
	d.mu.Lock()
	rewriter := d.rewriter
	d.mu.Unlock()
	if rewriter != nil {
		rctx, rcancel := context.WithTimeout(dctx, 15*time.Second)
		if rw, ok := rewriter.Rewrite(rctx, msg); ok {
			rw.SnapshotURL = msg.SnapshotURL
			rw.Severity = msg.Severity
			rw.Markdown = msg.Markdown
			rw.Lang = msg.Lang
			rw.EventID = msg.EventID
			rw.DedupKey = msg.DedupKey
			msg = rw
		}
		rcancel()
	}

	// token-bucket pacing: minimum interval = window/burst
	burst, window := ch.RateLimit()
	minInterval := window / time.Duration(max(burst, 1))

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// pace
		d.mu.Lock()
		waitUntil := d.nextAllow[name]
		now := d.clock()
		if now.Before(waitUntil) {
			d.nextAllow[name] = waitUntil.Add(minInterval)
		} else {
			d.nextAllow[name] = now.Add(minInterval)
		}
		d.mu.Unlock()
		if sleep := waitUntil.Sub(now); sleep > 0 {
			time.Sleep(sleep)
		}

		ctx, cancel := context.WithTimeout(dctx, 15*time.Second)
		err := ch.Send(ctx, msg)
		cancel()
		if err == nil {
			d.audit(&j, attempt, 200, "sent", nil)
			d.markHealth(name, true)
			span.SetAttributes(attribute.String("bell.channel.result", "sent"), attribute.Int("bell.channel.attempts", attempt))
			if d.OnEvent != nil {
				d.OnEvent("delivery", map[string]any{"notification_id": j.notification.ID, "channel": name, "status": "sent"})
			}
			return
		}
		lastErr = err
		d.audit(&j, attempt, 0, "failed", err)
		if attempt < maxAttempts && retryable(err) {
			time.Sleep(d.retryBase * time.Duration(1<<(attempt-1)))
			continue
		}
		break
	}
	d.markHealth(name, false)
	span.SetAttributes(attribute.String("bell.channel.result", "failed"), attribute.Int("bell.channel.attempts", maxAttempts))
	span.SetStatus(codes.Error, "delivery failed")
	span.RecordError(lastErr)
	if d.OnEvent != nil {
		d.OnEvent("delivery", map[string]any{"notification_id": j.notification.ID, "channel": name, "status": "failed"})
	}
	d.logger.ErrorContext(dctx, "delivery failed", "channel", name, "notification_id", j.notification.ID, "err", lastErr)
}

func (d *Dispatcher) markHealth(name string, okSend bool) {
	d.mu.Lock()
	if okSend {
		if d.health[name] > 0 {
			d.health[name] = 0
			if err := d.store.UpdateChannelHealth(context.Background(), name, "ok"); err != nil {
				d.logger.Warn("health reset failed", "channel", name, "err", err)
			}
		}
	} else {
		d.health[name]++
		if d.health[name] == healthFailMax {
			if err := d.store.UpdateChannelHealth(context.Background(), name, "degraded"); err != nil {
				d.logger.Warn("health mark failed", "channel", name, "err", err)
			}
			d.logger.Warn("channel degraded", "channel", name, "consecutive_failures", d.health[name])
		}
	}
	d.mu.Unlock()
}

func (d *Dispatcher) audit(j *job, attempt, code int, status string, err error) {
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	dl := &store.Delivery{
		NotificationID: j.notification.ID, ChannelName: j.channelName,
		Status: status, Attempt: attempt, ResponseCode: code, Error: errStr,
	}
	if aerr := d.store.InsertDelivery(context.Background(), dl); aerr != nil {
		d.logger.Warn("delivery audit insert failed", "err", aerr)
	}
}

// retryable decides whether an error is worth retrying: network errors and
// 5xx/429 yes; definite 4xx configuration errors no (the adapter strings
// carry the status as "http NNN").
func retryable(err error) bool {
	s := err.Error()
	if len(s) >= 8 && s[:5] == "http " {
		switch {
		case s[5:8] == "429":
			return true
		case s[5] >= '5':
			return true
		default:
			return false
		}
	}
	return true // network / platform errors retry
}

// stripRenderedTitle removes an existing severity prefix when re-rendering
// an escalated notification (the renderer adds a fresh one).
func stripRenderedTitle(title string) string {
	if i := strings.Index(title, "】"); i >= 0 && i < 24 {
		return title[i+len("】"):]
	}
	return title
}
