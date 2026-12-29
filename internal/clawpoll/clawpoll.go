// Package clawpoll maintains the experimental clawbot reply sessions: it is
// the core-owned stateful half of the stateful-session channel design --
// channel adapters must not start goroutines or touch the store, so the
// inbound polling loop lives here (next to channelcheck) and writes fresh
// reply contexts into the store for the adapter to consume at send time.
package clawpoll

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

const (
	// clawPollTimeout bounds one getupdates call.
	clawPollTimeout = 10 * time.Second
	// clawStaleAfter prunes sessions idle past a week (hygiene: the 24h
	// reply window rejects them long before this).
	clawStaleAfter = 7 * 24 * time.Hour
)

// Runner sweeps every enabled clawbot channel row on a fixed tick.
type Runner struct {
	db    *store.DB
	log   *slog.Logger
	clock func() time.Time
}

// NewRunner wires the session poll loop.
func NewRunner(db *store.DB, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.Default()
	}
	return &Runner{db: db, log: log, clock: time.Now}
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

// SweepOnce polls each enabled clawbot channel's inbound stream once and
// persists any fresh reply contexts. Per-channel errors are logged and
// never abort the sweep; stale sessions are pruned at the end.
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
		pctx, cancel := context.WithTimeout(ctx, clawPollTimeout)
		inbound, err := p.PollInbound(pctx)
		cancel()
		if err != nil {
			r.log.Warn("clawbot getupdates failed", "channel", row.Name, "err", err)
			continue
		}
		for _, ev := range inbound {
			quota := ev.QuotaHint
			if quota <= 0 {
				quota = channel.ClawDefaultQuota
			}
			s := &store.ClawSession{
				AppID:          p.AppID(),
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
