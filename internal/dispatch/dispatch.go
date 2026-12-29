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
	"strconv"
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
	Rewrite(ctx context.Context, msg bellapi.RenderedMessage, channelName, channelType string) (out bellapi.RenderedMessage, ok bool)
}

// Dispatcher fans notifications out to configured channels.
type Dispatcher struct {
	store    *store.DB
	logger   *slog.Logger
	renderer *render.Renderer
	rewriter Rewriter // optional AI text rewrite (nil = off)

	// OnEvent broadcasts to the SSE hub (may be nil in tests).
	OnEvent func(kind string, payload any)

	// OnDeliveryResult settles a subscription fan-out ledger row once the
	// delivery reaches a terminal outcome ("sent" / "failed"); nil disables
	// the callback.
	OnDeliveryResult func(notificationID string, subscriptionID int64, outcome string)

	// ClaimGate + OnClaim wire the mesh (ADR-029): before delivering, the
	// gate reports whether this node may send for the dedup key; a grant
	// then publishes the claim lease to the peers. Both may be nil
	// (single-node mode).
	ClaimGate func(dedupKey string) bool
	OnClaim   func(dedupKey string)

	mu        sync.Mutex
	channels  map[string]bellapi.Channel // name → live instance
	rows      map[string]chanRow         // name → type + config (subscriber targets build from it)
	derived   map[string]*derivedTarget  // queue key → live subscriber destination
	health    map[string]int             // consecutive failures per queue key
	nextAllow map[string]time.Time       // token-bucket pacing floor per channel (subscriber targets share it)
	queues    map[string]chan job        // queue key → worker queue
	retryBase time.Duration
	clock     func() time.Time
	queueSize int
	wg        sync.WaitGroup
	closeCtx  context.Context
	closeStop context.CancelFunc
}

type job struct {
	notification store.Notification
	channelName  string // the channel carrying it (audit, pacing, metrics)
	subscription int64  // subscriber the delivery is for (0 = rule broadcast)
	source       string
	sourceRef    string
	evType       string
	tags         map[string]string
	snapshotURL  string
	dedupCount   int
	dedupKey     string
	// rendered carries an already-rendered message (quiet-hours summaries
	// reuse the dispatcher's pacing/retry/audit pipeline); done receives the
	// terminal outcome for callers that wait synchronously.
	rendered *bellapi.RenderedMessage
	done     chan error
	// spanCtx carries the pipeline trace (ADR-033): the delivery worker runs
	// on another goroutine, so the channel span attaches to the original
	// trace via a remote parent instead of context propagation. Zero value
	// = untraced (OTel off).
	spanCtx trace.SpanContext
}

// Config assembles the dispatcher.
type Config struct {
	Store    *store.DB
	Logger   *slog.Logger
	Renderer *render.Renderer
	Rewriter Rewriter // optional AI text rewrite (nil = off)
	OnEvent  func(kind string, payload any)
	// OnDeliveryResult settles subscription ledger rows (see Dispatcher).
	OnDeliveryResult func(notificationID string, subscriptionID int64, outcome string)
	ClaimGate        func(dedupKey string) bool // mesh: may this node deliver?
	OnClaim          func(dedupKey string)      // mesh: publish the claim lease
	RetryBase        time.Duration              // default 1s (tests use milliseconds)
	Clock            func() time.Time
	QueueSize        int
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
	closeCtx, closeStop := context.WithCancel(context.Background())
	return &Dispatcher{
		closeCtx: closeCtx, closeStop: closeStop,
		store: cfg.Store, logger: logger, renderer: cfg.Renderer, rewriter: cfg.Rewriter, OnEvent: cfg.OnEvent,
		OnDeliveryResult: cfg.OnDeliveryResult,
		ClaimGate:        cfg.ClaimGate, OnClaim: cfg.OnClaim,
		channels: map[string]bellapi.Channel{}, rows: map[string]chanRow{}, derived: map[string]*derivedTarget{},
		health: map[string]int{}, nextAllow: map[string]time.Time{}, queues: map[string]chan job{},
		retryBase: retry, clock: clock, queueSize: qs,
	}
}

// SetRewriter wires the optional AI text rewrite after construction (the
// rewriter depends on AI providers, which are assembled later in main's
// startup order). Called once during startup, before any delivery.
func (d *Dispatcher) SetRewriter(rw Rewriter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rewriter = rw
}

// Reload (re)builds channel instances from enabled DB rows; starts one
// worker goroutine per channel. Existing workers drain on stop. Subscriber
// destinations are rebuilt from the new channel config (an edited server or
// token reaches every subscriber built on it); those whose channel is gone,
// or that sat idle past derivedIdleTTL, are closed.
func (d *Dispatcher) Reload(ctx context.Context) error {
	rows, err := d.store.ListEnabledChannels(ctx)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := map[string]bellapi.Channel{}
	nextRows := map[string]chanRow{}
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
		nextRows[row.Name] = chanRow{typ: row.Type, cfg: cfgMap}
		if _, running := d.queues[row.Name]; !running {
			q := make(chan job, d.queueSize)
			d.queues[row.Name] = q
			d.wg.Add(1)
			go d.worker(row.Name, q)
		}
	}
	// stop workers whose channels disappeared
	for name, q := range d.queues {
		if _, sub := d.derived[name]; sub {
			continue
		}
		if _, ok := next[name]; !ok {
			close(q)
			delete(d.queues, name)
		}
	}
	now := d.clock()
	for key, dt := range d.derived {
		row, ok := nextRows[dt.channel]
		var ch bellapi.Channel
		if ok && now.Sub(dt.lastUse) < derivedIdleTTL {
			if ch, err = channel.BuildFor(row.typ, row.cfg, dt.overrides); err != nil {
				d.logger.Warn("subscriber target rebuild failed, closing it", "channel", dt.channel, "err", err)
			}
		}
		if ch == nil {
			if q := d.queues[key]; q != nil {
				close(q)
				delete(d.queues, key)
			}
			delete(d.derived, key)
			delete(d.health, key)
			continue
		}
		dt.ch = ch
	}
	d.channels = next
	d.rows = nextRows
	d.logger.Info("channels loaded", "count", len(next), "subscriber_targets", len(d.derived))
	return nil
}

// Notify enqueues a notification to the named channels (async, never
// blocks the pipeline; full queues record skipped audit rows).
func (d *Dispatcher) Notify(n *store.Notification, channelNames []string, ev *bellapi.Event) {
	d.NotifyTargets(context.Background(), n, ChannelTargets(channelNames), ev)
}

// NotifyWithContext is Notify with a trace context: the pipeline span is
// carried into the async delivery workers so channel spans join the same
// trace as the gates that approved the notification.
func (d *Dispatcher) NotifyWithContext(ctx context.Context, n *store.Notification, channelNames []string, ev *bellapi.Event) {
	d.NotifyTargets(ctx, n, ChannelTargets(channelNames), ev)
}

// NotifyTargets enqueues a notification to each target — rule channels
// and subscriber destinations alike. One physical destination receives a
// notification once: a target resolving to an already-enqueued destination
// (a subscriber addressing the rule's own channel, two subscribers sharing
// an address) is skipped. Earlier targets win, so callers list the rule's
// channels first.
func (d *Dispatcher) NotifyTargets(ctx context.Context, n *store.Notification, targets []Target, ev *bellapi.Event) {
	sc := trace.SpanContextFromContext(ctx)
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		j := job{notification: *n, channelName: t.Channel, subscription: t.SubscriptionID, spanCtx: sc}
		if ev != nil {
			j.source, j.sourceRef, j.snapshotURL, j.dedupCount, j.dedupKey = ev.Source, ev.SourceRef, ev.SnapshotURL, ev.DedupCount, ev.DedupKey
			j.evType, j.tags = ev.Type, ev.Tags
		}
		status, err := d.enqueue(&j, t, seen)
		if status != "" {
			d.audit(&j, 0, 0, status, err)
			d.recordResult(&j, status)
		}
	}
}

// recordResult reports a terminal delivery outcome to the subscription
// ledger callback (rule broadcasts with subscription 0 and pre-rendered
// summaries are skipped).
func (d *Dispatcher) recordResult(j *job, status string) {
	if j.subscription == 0 || j.rendered != nil || d.OnDeliveryResult == nil {
		return
	}
	outcome := "failed"
	if status == "sent" || status == "skipped:mesh_claim" {
		outcome = "sent"
	}
	d.OnDeliveryResult(j.notification.ID, j.subscription, outcome)
}

// DeliverRendered pushes an already-rendered message (a quiet-hours summary)
// through the same channel queue as notifications — token-bucket pacing,
// exponential backoff, health tracking and delivery audit rows included. It
// blocks until the delivery reaches a terminal outcome so the caller can
// decide whether to flush and retry its held ledger rows.
func (d *Dispatcher) DeliverRendered(ctx context.Context, channelName string, overrides map[string]string, notificationID string, subscriptionID int64, msg bellapi.RenderedMessage) error {
	done := make(chan error, 1)
	j := job{
		notification: store.Notification{ID: notificationID},
		channelName:  channelName,
		subscription: subscriptionID,
		rendered:     &msg,
		done:         done,
	}
	status, err := d.enqueue(&j, Target{Channel: channelName, Overrides: overrides, SubscriptionID: subscriptionID}, map[string]bool{})
	if status != "" {
		d.audit(&j, 0, 0, status, err)
		if err != nil {
			return fmt.Errorf("%s: %w", status, err)
		}
		return fmt.Errorf("%s", status)
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// enqueue resolves the target's destination queue (building a subscriber
// destination on first use) and hands the job over without blocking. It
// returns a skipped:* status when the job did not get queued. The send
// happens under d.mu so a concurrent Reload can never close the queue in
// between (the select never blocks).
func (d *Dispatcher) enqueue(j *job, t Target, seen map[string]bool) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	row, known := d.rows[t.Channel]
	if !known || d.channels[t.Channel] == nil {
		return "skipped:unknown_channel", fmt.Errorf("channel %q not loaded", t.Channel)
	}
	key := t.Channel
	if ov := effectiveOverrides(row.cfg, t.Overrides); ov != nil {
		key = Target{Channel: t.Channel, Overrides: ov}.key()
		dt := d.derived[key]
		if dt == nil {
			ch, err := channel.BuildFor(row.typ, row.cfg, ov)
			if err != nil {
				return "skipped:bad_target", err
			}
			dt = &derivedTarget{ch: ch, channel: t.Channel, overrides: cloneOverrides(ov)}
			d.derived[key] = dt
			q := make(chan job, d.queueSize)
			d.queues[key] = q
			d.wg.Add(1)
			go d.worker(key, q)
		}
		dt.lastUse = d.clock()
	}
	if seen[key] {
		return "", nil // same destination already queued for this notification
	}
	seen[key] = true
	q := d.queues[key]
	if q == nil {
		return "skipped:unknown_channel", fmt.Errorf("channel %q not loaded", t.Channel)
	}
	select {
	case q <- *j:
		return "", nil
	default:
		return "skipped:queue_full", fmt.Errorf("channel %q queue full", t.Channel)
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
	d.closeStop()
	d.mu.Lock()
	for name, q := range d.queues {
		close(q)
		delete(d.queues, name)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *Dispatcher) worker(key string, q chan job) {
	defer d.wg.Done()
	for j := range q {
		d.deliver(key, j)
	}
}

// instance returns the live channel behind a queue key and whether it is a
// subscriber destination (nil when it vanished meanwhile).
func (d *Dispatcher) instance(key string) (bellapi.Channel, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dt := d.derived[key]; dt != nil {
		return dt.ch, true
	}
	return d.channels[key], false
}

func (d *Dispatcher) deliver(key string, j job) {
	name := j.channelName
	// one span per delivery (ADR-033), child of the pipeline trace via the
	// remote span context captured at enqueue time
	dctx := d.closeCtx
	if j.spanCtx.IsValid() {
		dctx = trace.ContextWithRemoteSpanContext(dctx, j.spanCtx)
	}
	dctx, span := otel.Tracer("mibee-bell/dispatch").Start(dctx, "bell.channel",
		trace.WithAttributes(
			attribute.String("bell.channel", name),
			attribute.String("bell.notification_id", j.notification.ID),
			attribute.Int64("bell.subscription_id", j.subscription),
		))
	defer span.End()
	finish := func(err error) {
		if j.done != nil {
			j.done <- err
		}
	}

	ch, subscriber := d.instance(key)
	if ch == nil {
		err := fmt.Errorf("channel %q vanished", name)
		d.audit(&j, 0, 0, "skipped:unknown_channel", err)
		d.recordResult(&j, "skipped:unknown_channel")
		span.SetAttributes(attribute.String("bell.channel.result", "skipped:unknown_channel"))
		finish(err)
		return
	}

	// mesh claim gate (ADR-029 §2): a peer holding a fresh lease means it
	// is delivering; we stand down (duplicate suppression, not alert loss —
	// the peer has the event via multicast ingest too)
	if d.ClaimGate != nil && j.dedupKey != "" {
		if !d.ClaimGate(j.dedupKey) {
			d.audit(&j, 0, 0, "skipped:mesh_claim", fmt.Errorf("peer holds the claim for %s", j.dedupKey))
			d.recordResult(&j, "skipped:mesh_claim")
			span.SetAttributes(attribute.String("bell.channel.result", "skipped:mesh_claim"))
			finish(nil) // a peer holds the claim and delivers
			return
		}
		if d.OnClaim != nil {
			d.OnClaim(j.dedupKey)
		}
	}

	// Per-channel daily budget (docs/channels.md, dispatch responsibilities):
	// paid channels trip on daily_budget_events -- skip and audit, never
	// block the other channels. Counts DISTINCT sent notifications for the
	// local day; fails open on store errors (a broken counter must not
	// silence alerts).
	if budget := d.dailyBudget(name); budget > 0 {
		now := d.clock()
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		sent, err := d.store.CountChannelSentSince(dctx, name, dayStart.UnixMilli())
		if err != nil {
			d.logger.WarnContext(dctx, "daily budget count failed, failing open", "channel", name, "err", err)
		} else if sent >= int64(budget) {
			berr := fmt.Errorf("daily budget of %d events reached", budget)
			d.audit(&j, 0, 0, "skipped:daily_budget", berr)
			d.recordResult(&j, "skipped:daily_budget")
			span.SetAttributes(attribute.String("bell.channel.result", "skipped:daily_budget"))
			d.logger.WarnContext(dctx, "daily budget reached, skipping", "channel", name, "budget", budget, "notification_id", j.notification.ID)
			finish(nil)
			return
		}
	}

	var msg bellapi.RenderedMessage
	if j.rendered != nil {
		msg = *j.rendered
	} else {
		// The merged-occurrence count may have grown after the first event
		// queued this job (dedup window): prefer the freshest stored count
		// so the rendered body carries ×N (#114).
		dedupCount := j.dedupCount
		if d.store != nil && j.dedupKey != "" {
			if cnt, err := d.store.LatestEventDedupCount(dctx, j.dedupKey); err == nil && cnt > dedupCount {
				dedupCount = cnt
			}
		}
		msg = d.renderer.Render(j.notification.Lang, render.Input{
			Title:       render.StripPrefix(j.notification.Title),
			Body:        j.notification.Body,
			Severity:    j.notification.Severity,
			Source:      j.source,
			SourceRef:   j.sourceRef,
			Type:        j.evType,
			Tags:        j.tags,
			SnapshotURL: j.snapshotURL,
			DedupCount:  dedupCount,
			EventID:     j.notification.EventID,
			DedupKey:    j.dedupKey,
			Escalated:   j.notification.Escalated,
			Resolved:    j.notification.Resolved,
		}, true)

		// optional AI style rewrite: text only, best-effort. The original
		// notification is already persisted — the rewrite layer can never
		// lose it; a rewrite failure sends the template text unchanged.
		d.mu.Lock()
		rewriter := d.rewriter
		d.mu.Unlock()
		if rewriter != nil {
			rctx, rcancel := context.WithTimeout(dctx, 15*time.Second)
			// per-channel rewrite style (#68): look up the channel row's type —
			// styles match by exact channel name first, then by type.
			chType := ""
			if row, known := d.rows[name]; known {
				chType = row.typ
			}
			if rw, ok := rewriter.Rewrite(rctx, msg, name, chType); ok {
				rw.SnapshotURL = msg.SnapshotURL
				rw.Severity = msg.Severity
				rw.Markdown = msg.Markdown
				rw.Lang = msg.Lang
				rw.EventID = msg.EventID
				rw.DedupKey = msg.DedupKey
				rw.Resolved = msg.Resolved // structure, not text: never the rewriter's call
				msg = rw
			}
			rcancel()
		}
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
		if sleep := waitUntil.Sub(now); sleep > 0 && !d.sleep(sleep) {
			return
		}

		ctx, cancel := context.WithTimeout(dctx, 15*time.Second)
		err := ch.Send(ctx, msg)
		cancel()
		if err == nil {
			d.audit(&j, attempt, 200, "sent", nil)
			d.markHealth(key, name, subscriber, true)
			d.recordResult(&j, "sent")
			span.SetAttributes(attribute.String("bell.channel.result", "sent"), attribute.Int("bell.channel.attempts", attempt))
			d.publishDelivery(j, "sent")
			finish(nil)
			return
		}
		lastErr = err
		d.audit(&j, attempt, 0, "failed", err)
		if attempt < maxAttempts && retryable(err) {
			if !d.sleep(d.retryBase * time.Duration(1<<(attempt-1))) {
				return
			}
			continue
		}
		break
	}
	d.markHealth(key, name, subscriber, false)
	d.recordResult(&j, "failed")
	span.SetAttributes(attribute.String("bell.channel.result", "failed"), attribute.Int("bell.channel.attempts", maxAttempts))
	span.SetStatus(codes.Error, "delivery failed")
	span.RecordError(lastErr)
	d.publishDelivery(j, "failed")
	d.logger.ErrorContext(dctx, "delivery failed", "channel", name, "subscription_id", j.subscription,
		"notification_id", j.notification.ID, "err", lastErr)
	finish(lastErr)
}

// sleep waits for dur unless the dispatcher is closing; false means abort.
func (d *Dispatcher) sleep(dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-d.closeCtx.Done():
		return false
	}
}

// publishDelivery tells the SSE hub (and the delivery metrics) the outcome.
func (d *Dispatcher) publishDelivery(j job, status string) {
	if d.OnEvent == nil {
		return
	}
	payload := map[string]any{"notification_id": j.notification.ID, "channel": j.channelName, "status": status}
	if j.subscription != 0 {
		payload["subscription_id"] = j.subscription
	}
	d.OnEvent("delivery", payload)
}

// markHealth tracks consecutive failed notifications per destination. A
// channel's own run of failures marks it degraded (persisted, shown on the
// channel card); a subscriber destination's run stays in memory — one
// person's bad address must not flag the shared channel.
func (d *Dispatcher) markHealth(key, name string, subscriber, okSend bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if okSend {
		if d.health[key] > 0 {
			d.health[key] = 0
			if subscriber {
				return
			}
			if err := d.store.UpdateChannelHealth(context.Background(), name, "ok"); err != nil {
				d.logger.Warn("health reset failed", "channel", name, "err", err)
			}
		}
		return
	}
	d.health[key]++
	if d.health[key] != healthFailMax {
		return
	}
	if subscriber {
		d.logger.Warn("subscriber destination failing", "channel", name, "consecutive_failures", d.health[key])
		return
	}
	if err := d.store.UpdateChannelHealth(context.Background(), name, "degraded"); err != nil {
		d.logger.Warn("health mark failed", "channel", name, "err", err)
	}
	d.logger.Warn("channel degraded", "channel", name, "consecutive_failures", d.health[key])
}

func (d *Dispatcher) audit(j *job, attempt, code int, status string, err error) {
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	dl := &store.Delivery{
		NotificationID: j.notification.ID, ChannelName: j.channelName,
		Status: status, Attempt: attempt, ResponseCode: code, Error: errStr,
		SubscriptionID: j.subscription,
	}
	if aerr := d.store.InsertDelivery(context.Background(), dl); aerr != nil {
		d.logger.Warn("delivery audit insert failed", "err", aerr)
	}
}

// dailyBudget returns the channel row's daily_budget_events cap
// (0 = none / unparsable). Paid channels use it to trip at N events per
// local day (docs/channels.md).
func (d *Dispatcher) dailyBudget(name string) int {
	d.mu.Lock()
	row, ok := d.rows[name]
	d.mu.Unlock()
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(row.cfg["daily_budget_events"]))
	if err != nil || n < 0 {
		return 0
	}
	return n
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
