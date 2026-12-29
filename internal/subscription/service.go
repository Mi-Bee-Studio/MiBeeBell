package subscription

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/dispatch"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// FlushInterval is how often the sweeper looks for quiet windows that
// ended: a summary goes out at most this long after the window closes.
const FlushInterval = time.Minute

// heldMaxAge bounds an undeliverable summary: held items older than this
// (channel deleted, address broken for two days) are discarded with an
// error log instead of being retried forever.
const heldMaxAge = 48 * time.Hour

// Config assembles the Service.
type Config struct {
	DB         *store.DB
	Logger     *slog.Logger
	Location   *time.Location // quiet hours are local to this zone (render.timezone); nil = time.Local
	Lang       string         // summary language (render.default_lang)
	Clock      func() time.Time
	Dispatcher *dispatch.Dispatcher // quiet-hours summaries ride the dispatcher queue (pacing/retry/audit)
}

// Service holds the live subscription list (hot-reloaded on every edit),
// expands notifications into subscriber targets, and sends the quiet-hours
// summaries.
type Service struct {
	db     *store.DB
	logger *slog.Logger
	loc    *time.Location
	lang   string
	clock  func() time.Time
	disp   *dispatch.Dispatcher

	mu      sync.RWMutex
	subs    []store.Subscription
	claim   func(key string) bool // mesh: may this node send? (nil = single node)
	onClaim func(key string)
}

// New builds the service; call Reload before it expands anything.
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, logger: cfg.Logger, loc: cfg.Location, lang: cfg.Lang, clock: cfg.Clock, disp: cfg.Dispatcher}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if s.loc == nil {
		s.loc = time.Local
	}
	if s.clock == nil {
		s.clock = time.Now
	}
	return s
}

// SetLocale updates the quiet-hours timezone and render language hot.
func (s *Service) SetLocale(loc *time.Location, lang string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if loc != nil {
		s.loc = loc
	}
	if lang != "" {
		s.lang = lang
	}
}

// SetClaimGate wires the mesh claim lease (ADR-029) so that one node sends
// a given quiet-hours summary; the others mark theirs as sent by a peer.
func (s *Service) SetClaimGate(gate func(key string) bool, claim func(key string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claim, s.onClaim = gate, claim
}

// Reload re-reads the subscriptions (called after every subscription,
// channel or rule edit — the same hook as the dispatcher's).
func (s *Service) Reload(ctx context.Context) error {
	subs, err := s.db.ListSubscriptions(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.subs = subs
	s.mu.Unlock()
	return nil
}

// Subscriptions returns the live list (a copy).
func (s *Service) Subscriptions() []store.Subscription {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]store.Subscription(nil), s.subs...)
}

// resolveQuiet resolves `@name` quiet-hour references to a named mute
// interval (#130): the interval's window/timezone/exceptions become the
// effective quiet window for this evaluation. Broken references fail open
// (never swallow alerts).
func (s *Service) resolveQuiet(ctx context.Context, sub store.Subscription) (store.Subscription, time.Time) {
	now := s.clock()
	if strings.HasPrefix(sub.QuietHours, "@") {
		name := strings.TrimPrefix(sub.QuietHours, "@")
		if s.db != nil {
			if iv, err := s.db.FindMuteIntervalByName(ctx, name); err == nil && iv != nil {
				sub.QuietHours = iv.CronExpr
				loc := s.loc
				if iv.Timezone != "" {
					if l, lerr := time.LoadLocation(iv.Timezone); lerr == nil {
						loc = l
					}
				}
				now = now.In(loc)
				day := now.Format("2006-01-02")
				for _, ex := range iv.Exceptions {
					if ex == day {
						sub.QuietHours = "" // exception date: no quiet window today
						break
					}
				}
				return sub, now
			}
		}
		sub.QuietHours = "" // unknown interval: fail open
		return sub, now.In(s.loc)
	}
	return sub, now.In(s.loc)
}

// Expand decides every subscription's share of a notification, records the
// decisions in the fan-out ledger, and returns the destinations to deliver
// to now (held and dropped ones are not returned). It never blocks on
// delivery and never fails the notification: a ledger write error is
// logged and the delivery goes ahead.
func (s *Service) Expand(ctx context.Context, n *store.Notification, ev *bellapi.Event) []dispatch.Target {
	if n == nil || ev == nil {
		return nil
	}
	subs := s.Subscriptions()
	if len(subs) == 0 {
		return nil
	}
	var (
		alarm   *bellapi.Event
		fetched bool
	)
	firing := func() *bellapi.Event {
		if !fetched {
			fetched = true
			if s.db != nil && ev.DedupKey != "" {
				a, err := s.db.LastFiringEvent(ctx, ev.DedupKey)
				if err != nil {
					s.logger.Warn("subscription: alarm lookup for recovery failed", "dedup_key", ev.DedupKey, "err", err)
				}
				alarm = a
			}
		}
		return alarm
	}
	var out []dispatch.Target
	for _, sub0 := range subs {
		sub, now := s.resolveQuiet(ctx, sub0)
		outcome := Decide(sub, n, ev, now, firing)
		if outcome == "" {
			continue
		}
		metrics.SubscriptionFanout.WithLabelValues(metricOutcome(outcome)).Inc()
		if s.db != nil {
			ledgerOutcome := outcome
			if outcome == store.RecipientDelivered {
				ledgerOutcome = store.RecipientQueued // settled by the dispatcher result callback
			}
			if err := s.db.InsertRecipient(ctx, store.Recipient{NotificationID: n.ID, SubscriptionID: sub.ID,
				DedupKey: ev.DedupKey, Outcome: ledgerOutcome}); err != nil {
				s.logger.Warn("subscription: ledger write failed", "subscription", sub.Name, "err", err)
			}
		}
		if outcome == store.RecipientDelivered {
			out = append(out, dispatch.Target{Channel: sub.Channel, Overrides: sub.Overrides, SubscriptionID: sub.ID})
		}
	}
	return out
}

func metricOutcome(o string) string {
	if o == store.RecipientDropped {
		return "dropped"
	}
	return o
}

// Run sweeps for ended quiet windows every interval until ctx is done.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = FlushInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Flush(ctx); err != nil {
				s.logger.Warn("quiet-hours summary sweep failed", "err", err)
			}
		}
	}
}

// Flush sends the summary of every subscription whose quiet window has
// ended and that still holds notifications. A failed send is retried on
// the next sweep; a subscription that is gone or disabled has its held
// items discarded, as do items older than heldMaxAge.
func (s *Service) Flush(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	ids, err := s.db.SubscriptionsWithHeld(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	byID := map[int64]store.Subscription{}
	for _, sub := range s.Subscriptions() {
		byID[sub.ID] = sub
	}
	now := s.clock()
	for _, id := range ids {
		held, err := s.db.HeldRecipients(ctx, id)
		if err != nil {
			return err
		}
		if len(held) == 0 {
			continue
		}
		sub, ok := byID[id]
		switch {
		case !ok || !sub.Enabled:
			s.discard(ctx, id, held, "subscription gone or disabled")
			continue
		case func() bool {
			resolved, rnow := s.resolveQuiet(ctx, sub)
			return InQuietHours(resolved.QuietHours, rnow)
		}():
			continue // still quiet
		}
		msg := BuildSummary(sub, held, s.lang, s.loc)
		if s.peerSends(sub, now) {
			s.markFlushed(ctx, held, now)
			metrics.QuietSummaries.WithLabelValues("peer").Inc()
			continue
		}
		if err := s.send(ctx, sub, held, msg); err != nil {
			if now.Sub(held[0].CreatedAt) > heldMaxAge {
				s.logger.Error("quiet-hours summary undeliverable, discarding", "subscription", sub.Name,
					"held", len(held), "err", err)
				s.discard(ctx, id, held, "undeliverable past max age")
				continue
			}
			metrics.QuietSummaries.WithLabelValues("failed").Inc()
			s.logger.Warn("quiet-hours summary send failed, retrying next sweep", "subscription", sub.Name, "err", err)
			continue
		}
		s.markFlushed(ctx, held, now)
		metrics.QuietSummaries.WithLabelValues("sent").Inc()
		s.logger.Info("quiet-hours summary sent", "subscription", sub.Name, "held", len(held))
	}
	return nil
}

// peerSends consults the mesh claim lease: true when a peer is sending
// this summary (same subscription, same day, same window).
func (s *Service) peerSends(sub store.Subscription, now time.Time) bool {
	s.mu.RLock()
	gate, claim := s.claim, s.onClaim
	s.mu.RUnlock()
	if gate == nil {
		return false
	}
	key := fmt.Sprintf("quiet-summary/%s/%s/%s", sub.Name, now.In(s.loc).Format("2006-01-02"), sub.QuietHours)
	if !gate(key) {
		return true
	}
	if claim != nil {
		claim(key)
	}
	return false
}

func (s *Service) markFlushed(ctx context.Context, held []store.HeldItem, at time.Time) {
	ids := make([]int64, len(held))
	for i, h := range held {
		ids[i] = h.ID
	}
	if err := s.db.MarkRecipientsFlushed(ctx, ids, at); err != nil {
		s.logger.Warn("quiet-hours summary: marking held items failed", "err", err)
	}
}

func (s *Service) discard(ctx context.Context, id int64, held []store.HeldItem, why string) {
	s.logger.Info("quiet-hours held items discarded", "subscription_id", id, "held", len(held), "reason", why)
	s.markFlushed(ctx, held, s.clock())
	metrics.QuietSummaries.WithLabelValues("discarded").Inc()
}

// send delivers a quiet-hours summary through the dispatcher so it shares
// the channel token bucket, exponential backoff, health tracking and audit
// rows with notifications (#114). The first held notification anchors the
// audit rows (it exists in the notifications table).
func (s *Service) send(ctx context.Context, sub store.Subscription, held []store.HeldItem, msg bellapi.RenderedMessage) error {
	if s.disp == nil {
		ch, err := BuildTarget(ctx, s.db, sub)
		if err != nil {
			return err
		}
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return ch.Send(sctx, msg)
	}
	anchor := ""
	if len(held) > 0 {
		anchor = held[0].NotificationID
	}
	return s.disp.DeliverRendered(ctx, sub.Channel, sub.Overrides, anchor, sub.ID, msg)
}

// BuildTarget instantiates the subscriber's destination: their channel's
// type and stored config with their recipient overrides applied (the test
// button and the summary share it).
func BuildTarget(ctx context.Context, db *store.DB, sub store.Subscription) (bellapi.Channel, error) {
	rows, err := db.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Name != sub.Channel {
			continue
		}
		if !row.Enabled {
			return nil, fmt.Errorf("channel %q is disabled", sub.Channel)
		}
		var cfg map[string]string
		if row.ConfigJSON != "" {
			if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
				return nil, fmt.Errorf("channel %q config: %w", sub.Channel, err)
			}
		}
		return channel.BuildFor(row.Type, cfg, sub.Overrides)
	}
	return nil, fmt.Errorf("channel %q not found", sub.Channel)
}

// EscalationExpansion resolves a rule's escalate_to entries for an
// escalation firing: plain channel names pass through as channel targets;
// an entry with an @ prefix names a SUBSCRIPTION — that person is paged at
// their own destination, bypassing their quiet hours (an escalation is by
// definition the loud path; whoever the rule pages must be reachable).
// A @entry with no matching subscription is skipped (the rule outlived
// the person's subscription). Selector-matching subscribers are NOT
// implicitly paged — only what the rule explicitly names.
func (s *Service) EscalationExpansion(ctx context.Context, n *store.Notification, ev *bellapi.Event, escalateTo []string) []dispatch.Target {
	if n == nil || len(escalateTo) == 0 {
		return nil
	}
	// The event may have been pruned before the escalation fired: never
	// dereference a nil ev (the escalation sweeper has no recover; #114).
	dedupKey := ""
	if ev != nil {
		dedupKey = ev.DedupKey
	}
	var targets []dispatch.Target
	byName := map[string]store.Subscription{}
	for _, sub := range s.Subscriptions() {
		byName[sub.Name] = sub
	}
	for _, entry := range escalateTo {
		if name, ok := strings.CutPrefix(entry, "@"); ok {
			sub, ok := byName[name]
			if !ok || !sub.Enabled {
				s.logger.Warn("escalation: subscription not found, skipping", "entry", entry)
				continue
			}
			if s.db != nil {
				if err := s.db.InsertRecipient(ctx, store.Recipient{NotificationID: n.ID, SubscriptionID: sub.ID,
					DedupKey: dedupKey, Outcome: store.RecipientQueued}); err != nil {
					s.logger.Warn("subscription: ledger write failed", "subscription", sub.Name, "err", err)
				}
			}
			metrics.SubscriptionFanout.WithLabelValues("delivered").Inc()
			targets = append(targets, dispatch.Target{Channel: sub.Channel, Overrides: sub.Overrides, SubscriptionID: sub.ID})
			continue
		}
		targets = append(targets, dispatch.Target{Channel: entry})
	}
	return targets
}
