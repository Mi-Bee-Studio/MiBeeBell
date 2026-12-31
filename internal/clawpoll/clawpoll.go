// Package clawpoll maintains the experimental clawbot reply sessions: it is
// the core-owned stateful half of the stateful-session channel design --
// channel adapters must not start goroutines or touch the store, so the
// inbound polling loop lives here (next to channelcheck) and writes fresh
// reply contexts into the store for the adapter to consume at send time.
// The iLink getUpdates cursor is persisted per bot identity so restarts do
// not skip inbound windows, and a -14 account pause suppresses polling for
// one hour.
package clawpoll

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

const (
	// clawPollTimeout bounds one getupdates long-poll call.
	clawPollTimeout = 45 * time.Second
	// clawStaleAfter prunes sessions idle past a week (hygiene: the 24h
	// reply window rejects them long before this).
	clawStaleAfter = 7 * 24 * time.Hour
	// clawPauseDuration is the iLink -14 account pause window.
	clawPauseDuration = time.Hour
)

// Runner sweeps every enabled clawbot channel row on a fixed tick.
type Runner struct {
	db     *store.DB
	log    *slog.Logger
	clock  func() time.Time
	mu     sync.Mutex
	paused map[string]time.Time // bot id -> paused until
}

// NewRunner wires the session poll loop.
func NewRunner(db *store.DB, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.Default()
	}
	return &Runner{db: db, log: log, clock: time.Now, paused: map[string]time.Time{}}
}

// WithClock injects a deterministic clock (tests).
func (r *Runner) WithClock(fn func() time.Time) *Runner { r.clock = fn; return r }

// Run blocks until ctx is done, sweeping on the given cadence.
func (r *Runner) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 15 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.SweepOnce(ctx); err != nil {
				r.log.Warn("clawbot session sweep failed", "err", err)
			}
		}
	}
}

func (r *Runner) isPaused(botID string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.paused[botID]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(r.paused, botID)
		return false
	}
	return true
}

func (r *Runner) pause(botID string, now time.Time) {
	r.mu.Lock()
	r.paused[botID] = now.Add(clawPauseDuration)
	r.mu.Unlock()
}

// SweepOnce polls each enabled clawbot channel's inbound stream once and
// persists any fresh reply contexts and cursor updates. Per-channel errors
// are logged and never abort the sweep; stale sessions are pruned at the end.
func (r *Runner) SweepOnce(ctx context.Context) error {
	rows, err := r.db.ListChannels(ctx)
	if err != nil {
		return err
	}
	now := r.clock()
	for _, row := range rows {
		if !row.Enabled || row.Type != "clawbot" {
			continue
		}
		var cfg map[string]string
		if row.ConfigJSON != "" {
			if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
				r.log.Warn("clawbot config not JSON", "channel", row.Name, "err", err)
				continue
			}
		}
		p, err := channel.NewClawPoller(cfg)
		if err != nil {
			r.log.Warn("clawbot poller build failed", "channel", row.Name, "err", err)
			continue
		}
		botID := p.BotID()
		if r.isPaused(botID, now) {
			continue
		}
		cursor, err := r.db.GetClawCursor(ctx, botID)
		if err != nil {
			r.log.Warn("clawbot cursor read failed", "channel", row.Name, "err", err)
			continue
		}
		p.SetCursor(cursor)
		pctx, cancel := context.WithTimeout(ctx, clawPollTimeout)
		inbound, err := p.PollInbound(pctx)
		cancel()
		if err != nil {
			if errors.Is(err, channel.ErrClawSessionPaused) {
				r.pause(botID, now)
				r.log.Warn("clawbot account session paused for 1h (-14)", "channel", row.Name)
				continue
			}
			r.log.Warn("clawbot getupdates failed", "channel", row.Name, "err", err)
			continue
		}
		if next := p.Cursor(); next != "" && next != cursor {
			if err := r.db.SetClawCursor(ctx, botID, next); err != nil {
				r.log.Warn("clawbot cursor persist failed", "channel", row.Name, "err", err)
			}
		}
		if len(inbound) > 0 {
			r.log.Info("clawbot inbound received", "channel", row.Name, "count", len(inbound))
		}
		for _, ev := range inbound {
			quota := ev.QuotaHint
			if quota <= 0 {
				quota = channel.ClawDefaultQuota
			}
			s := &store.ClawSession{
				AppID:          botID,
				OpenID:         ev.OpenID,
				ContextToken:   ev.ContextToken,
				QuotaRemaining: quota,
				LastInboundAt:  now,
			}
			if err := r.db.UpsertClawSession(ctx, s); err != nil {
				r.log.Warn("clawbot session upsert failed", "channel", row.Name, "openid", ev.OpenID, "err", err)
			}
		}
	}
	if n, err := r.db.DeleteStaleClawSessions(ctx, clawStaleAfter); err != nil {
		r.log.Warn("clawbot stale session prune failed", "err", err)
	} else if n > 0 {
		r.log.Info("clawbot stale sessions pruned", "count", n)
	}
	return nil
}
