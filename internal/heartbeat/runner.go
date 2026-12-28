package heartbeat

import (
	"context"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus (same indirection as the ingest
// handlers — keeps the runner testable without wiring the real bus).
type Publisher interface {
	Publish(ev *bellapi.Event)
}

// Runner is the dead man's switch loop: scan monitored tokens, raise one
// timeout event per outage, expose per-source gauges. Zero monitored
// tokens → the scan is a single cheap query per tick.
type Runner struct {
	db    *store.DB
	bus   Publisher
	node  string
	log   *slog.Logger
	clock func() time.Time
	hook  func(source, name, state string) // SSE heartbeat state surface (#125)
}

// NewRunner wires the watchdog against the store and bus (node stamps the
// generated events, same convention as the ingest handlers).
func NewRunner(db *store.DB, bus Publisher, node string, log *slog.Logger) *Runner {
	return &Runner{db: db, bus: bus, node: node, log: log, clock: time.Now}
}

// WithHook registers a state observer (timeout raised).
func (r *Runner) WithHook(fn func(source, name, state string)) *Runner {
	r.hook = fn
	return r
}

// WithClock injects a deterministic clock (tests).
func (r *Runner) WithClock(fn func() time.Time) *Runner {
	r.clock = fn
	return r
}

// Run blocks until ctx is done, scanning every `every`.
func (r *Runner) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.ScanOnce(ctx); err != nil {
				r.log.Warn("heartbeat scan failed", "err", err)
			}
		}
	}
}

// ScanOnce is one watchdog pass (exported for tests and manual triggers).
func (r *Runner) ScanOnce(ctx context.Context) error {
	watches, err := r.db.ListHeartbeatMonitored(ctx)
	if err != nil {
		return err
	}
	now := r.clock()
	nowMS := now.UnixMilli()
	for _, w := range watches {
		metrics.HeartbeatLastBeat.WithLabelValues(w.Source).Set(beatAgeSeconds(w, nowMS))
		if !ShouldAlert(w, nowMS) {
			continue
		}
		// Confirm the event is enqueued BEFORE committing the alerted state:
		// a bounded bus that refuses must leave the watch un-alerted so the
		// next scan retries instead of losing the outage notification (#115).
		if !reliablePublish(r.bus, TimeoutEvent(w, now, r.node)) {
			r.log.Warn("heartbeat event bus full, alert deferred to next scan", "source", w.Source)
			continue
		}
		if err := r.db.SetHeartbeatState(ctx, w.TokenID, store.HeartbeatAlerted); err != nil {
			r.log.Warn("heartbeat mark alerted failed", "source", w.Source, "err", err)
			continue
		}
		metrics.HeartbeatTimeouts.WithLabelValues(w.Source).Inc()
		if r.hook != nil {
			r.hook(w.Source, w.Name, "down")
		}
		r.log.Warn("heartbeat timeout", "source", w.Source, "timeout_s", w.TimeoutS,
			"last_beat", time.UnixMilli(w.LastBeatMS).Format(time.RFC3339))
	}
	return nil
}

// reliablePublish reports whether the publisher accepted the event. The
// bounded bus exposes TryPublish (never evicts on full); plain test
// publishers fall back to Publish and are treated as accepted.
func reliablePublish(p Publisher, ev *bellapi.Event) bool {
	if tp, ok := p.(interface{ TryPublish(*bellapi.Event) bool }); ok {
		return tp.TryPublish(ev)
	}
	p.Publish(ev)
	return true
}

// beatAgeSeconds is 0 for never-beat rows (gauge parked at zero; the
// "never beat" state is visible via the management API, not the gauge).
func beatAgeSeconds(w store.HeartbeatWatch, nowMS int64) float64 {
	if w.LastBeatMS == 0 {
		return 0
	}
	return float64(nowMS-w.LastBeatMS) / 1000
}
