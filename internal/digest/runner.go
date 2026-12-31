package digest

import (
	"context"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// Runner is the daily-digest loop: one check per minute, fired when the
// configured hour is crossed and the day has no recorded digest yet.
type Runner struct {
	db    *store.DB
	log   *slog.Logger
	loc   *time.Location
	clock func() time.Time
	cfgFn func() Config // live config source (settings reload = restart, so a snapshot would do; the indirection keeps tests single-purpose)
}

// NewRunner wires the digest loop. cfgFn is the LIVE config source (the
// settings API mutates the same config object), so a PUT takes effect on
// the next minute tick without a restart. tz is the render timezone
// ("" = local).
func NewRunner(db *store.DB, tz string, log *slog.Logger, cfgFn func() Config) *Runner {
	loc := time.Local
	if tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		} else {
			log.Warn("digest timezone invalid, falling back to local", "tz", tz)
		}
	}
	return &Runner{db: db, log: log, loc: loc, clock: time.Now, cfgFn: cfgFn}
}

// WithClock injects a deterministic clock (tests).
func (r *Runner) WithClock(fn func() time.Time) *Runner { r.clock = fn; return r }

// Run blocks until ctx is done, checking once a minute.
func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.Tick(ctx, false)
		}
	}
}

// TickResult is what one tick did; the settings test button surfaces it
// instead of assuming "sent".
type TickResult struct {
	Sent    bool
	Skipped string // "" when delivered: "min_count" | "no_channel" | "not_due" | "error"
	Count   int    // notifications in the window
}

// Tick runs one due-check (manual = the settings test button: force-send
// without consuming the day's delivery-once slot).
func (r *Runner) Tick(ctx context.Context, manual bool) TickResult {
	cfg := r.cfgFn()
	now := r.clock()
	lastDay, err := r.db.GetDigestLastDay(ctx)
	if err != nil {
		r.log.Warn("digest state read failed", "err", err)
		return TickResult{Skipped: "error"}
	}
	if !manual && !ShouldSend(cfg, now, r.loc, lastDay) {
		return TickResult{Skipped: "not_due"}
	}
	fromMS, toMS := DayWindow(now, r.loc)
	rows, err := r.db.ListNotifications(ctx, store.NotificationFilter{Since: fromMS, Before: toMS, Limit: 500})
	if err != nil {
		r.log.Warn("digest window query failed", "err", err)
		return TickResult{Skipped: "error"}
	}
	msg := Build(cfg, rows, time.UnixMilli(fromMS), r.loc)
	if msg == nil {
		r.log.Info("digest skipped (below min count)", "notifications", len(rows))
		if manual {
			r.log.Info("digest test: nothing to send")
		}
		if !manual {
			// Yesterday's window is final once the due hour is reached; record
			// the day as handled so the minute loop does not re-query and log
			// the same skip until midnight.
			if err := r.db.MarkDigestSent(ctx, now.In(r.loc).Format("2006-01-02"), now.UnixMilli()); err != nil {
				r.log.Warn("digest state write failed", "err", err)
			}
		}
		return TickResult{Skipped: "min_count", Count: len(rows)}
	}
	channels, err := r.db.ListChannels(ctx)
	if err != nil {
		r.log.Warn("digest channel list failed", "err", err)
		return TickResult{Skipped: "error"}
	}
	sent := Send(ctx, channels, cfg.Channels, *msg)
	if sent == 0 {
		r.log.Warn("digest delivery failed: no target channel reached",
			"notifications", len(rows), "targets", len(cfg.Channels))
		return TickResult{Skipped: "no_channel", Count: len(rows)}
	}
	r.log.Info("digest delivered", "notifications", len(rows), "channels", sent)
	if !manual {
		if err := r.db.MarkDigestSent(ctx, now.In(r.loc).Format("2006-01-02"), now.UnixMilli()); err != nil {
			r.log.Warn("digest state write failed", "err", err)
		}
	}
	return TickResult{Sent: true, Count: len(rows)}
}
