package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/muteinterval"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── gate 1: silence ────────────────────────────────────────────────────

// silenceGate drops events inside a maintenance window (docs/pipeline.md
// §2.1). Resolved events never silence (a resolve must stay visible).
// The gate fails open: on lookup error the event passes.
type silenceGate struct {
	source func(ctx context.Context) ([]store.Silence, error)
	db     *store.DB // optional: resolves bonus `@name` mute intervals (#130)
	logger *slog.Logger
	clock  func() time.Time
}

func newSilenceGate(source func(ctx context.Context) ([]store.Silence, error), logger *slog.Logger, clock func() time.Time) *silenceGate {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = time.Now
	}
	return &silenceGate{source: source, logger: logger, clock: clock}
}

func (g *silenceGate) Name() string         { return "silence" }
func (g *silenceGate) Stage() bellapi.Stage { return bellapi.StagePostRoute }

func (g *silenceGate) Process(ctx context.Context, ev *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() {
		return bellapi.Decision{}, nil
	}
	list, err := g.source(ctx)
	if err != nil {
		g.logger.Warn("silence lookup failed, failing open", "err", err)
		return bellapi.Decision{}, nil
	}
	now := g.clock()
	var intervals []store.MuteInterval
	if g.db != nil {
		for _, s := range list {
			if strings.HasPrefix(s.CronExpr, "@") {
				if ivs, ierr := g.db.ListMuteIntervals(ctx); ierr == nil {
					intervals = ivs
				}
				break
			}
		}
	}
	for _, s := range list {
		if !g.active(s, now, intervals) {
			continue
		}
		if s.Match.Matches(ev) {
			return bellapi.Decision{Drop: true, Reason: fmt.Sprintf("silence #%d", s.ID)}, nil
		}
	}
	return bellapi.Decision{}, nil
}

// active resolves `@name` named mute intervals (#130) or the legacy
// absolute/daily window.
func (g *silenceGate) active(s store.Silence, now time.Time, intervals []store.MuteInterval) bool {
	if strings.HasPrefix(s.CronExpr, "@") {
		name := strings.TrimPrefix(s.CronExpr, "@")
		for _, iv := range intervals {
			if iv.Name == name {
				return muteinterval.Active(iv.CronExpr, iv.Timezone, iv.Exceptions, now)
			}
		}
		return false
	}
	return activeWindow(s, now)
}

// activeWindow reports whether a silence covers now: an absolute
// starts_at..ends_at window, or the daily "HH:MM-HH:MM" cron form
// (wrapping midnight supported).
func activeWindow(s store.Silence, now time.Time) bool {
	if s.CronExpr != "" {
		start, end, err := parseDailyWindow(s.CronExpr)
		if err != nil {
			return false
		}
		m := now.Hour()*60 + now.Minute()
		if start <= end {
			return m >= start && m < end
		}
		return m >= start || m < end // e.g. 23:00-06:00
	}
	return !now.Before(s.StartsAt) && now.Before(s.EndsAt)
}

// parseDailyWindow parses "HH:MM-HH:MM" into minutes of day.
func parseDailyWindow(s string) (int, int, error) {
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("bad daily window %q", s)
	}
	start, err := parseHM(parts[0])
	if err != nil {
		return 0, 0, err
	}
	end, err := parseHM(parts[1])
	if err != nil {
		return 0, 0, err
	}
	return start, end, nil
}

func parseHM(s string) (int, error) {
	parts := strings.SplitN(strings.TrimSpace(s), ":", 2)
	if len(parts) != 2 {
		return 0, fmt.Errorf("bad HH:MM %q", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("bad hour in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("bad minute in %q", s)
	}
	return h*60 + m, nil
}

// ── gate 2: dedup ──────────────────────────────────────────────────────

// dedupGate merges repeated events with the same dedup key within the rule's
// window: the first passes, repeats drop while the merged count is written
// back onto the newest events row (×N history). Resolved events pass and
// close the occurrence (Forget): a firing after a recovery is a new
// occurrence, never a duplicate of the fault before it.
type dedupGate struct {
	window time.Duration // fallback when the rule has no override
	db     *store.DB
	clock  func() time.Time

	mu     sync.Mutex
	seen   map[string]time.Time
	counts map[string]int
}

func newDedupGate(db *store.DB, clock func() time.Time) *dedupGate {
	if clock == nil {
		clock = time.Now
	}
	return &dedupGate{window: time.Minute, db: db, clock: clock, seen: map[string]time.Time{}, counts: map[string]int{}}
}

func (g *dedupGate) Name() string         { return "dedup" }
func (g *dedupGate) Stage() bellapi.Stage { return bellapi.StagePostRoute }

func (g *dedupGate) Process(ctx context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() {
		g.Forget(ev.DedupKey)
		return bellapi.Decision{}, nil
	}
	window := g.window
	if fs, ok := st.(*State); ok {
		if rl := fs.Rule(); rl != nil && rl.DedupSeconds > 0 {
			window = time.Duration(rl.DedupSeconds) * time.Second
		}
	}
	now := g.clock()
	key := ev.DedupKey

	g.mu.Lock()
	last, seen := g.seen[key]
	if seen && now.Sub(last) < window {
		g.counts[key]++
		count := g.counts[key]
		g.seen[key] = now
		g.mu.Unlock()
		ev.DedupCount = count // merged count travels with the event into rendering (#114)
		if g.db != nil {
			if err := g.db.UpdateEventDedupCount(ctx, key, count); err != nil {
				return bellapi.Decision{}, fmt.Errorf("dedup count writeback: %w", err)
			}
		}
		return bellapi.Decision{Drop: true, Reason: fmt.Sprintf("dedup ×%d", count)}, nil
	}
	g.seen[key] = now
	g.counts[key] = 1
	g.mu.Unlock()
	if ev.DedupCount <= 0 {
		ev.DedupCount = 1
	}
	return bellapi.Decision{}, nil
}

// Forget drops the merge window of a dedup key — a resolve closed the
// occurrence (the runner calls it for every resolved event).
func (g *dedupGate) Forget(dedupKey string) {
	g.mu.Lock()
	delete(g.seen, dedupKey)
	delete(g.counts, dedupKey)
	g.mu.Unlock()
}

// ── gate 3: cooldown ───────────────────────────────────────────────────

// cooldownGate throttles re-occurring alerts (anti-flap). Semantics:
//   - in-process: per (rule × source × source_ref) precise window —
//     different cameras, and different sources (ref-less events such as
//     heartbeats included), under one rule never throttle each other;
//   - after restart: the persisted rule-level anchor (rules.last_triggered_at,
//     written by the runner on every pass) throttles the whole rule for the
//     remaining window — same recovery semantics as Steward's
//     notification_rules.cooldown_minutes.
//
// The rule-level anchor is consulted only when it predates this gate
// (started): a pass made by this process is already tracked per key, and
// reading its anchor for a key with no history would let one camera — or,
// under a rule spanning several sources, one team — swallow every other
// key's first alert for the whole window.
//
// A drop is never the end of a state change the user has not seen: a firing
// whose dedup key the user last saw RESOLVED re-opens the alert, so it is
// deferred to the window end (cooldown_deferrals, delivered by the runner's
// sweep unless a resolve cancels it). Repeats of an alert still shown firing,
// and keys never shown, keep the plain anti-flap drop.
//
// Resolved events bypass (they must never be throttled).
type cooldownGate struct {
	db      *store.DB
	clock   func() time.Time
	logger  *slog.Logger
	started time.Time // ms precision, like the stored anchor; older anchors = previous run

	mu   sync.Mutex
	last map[string]time.Time // cooldownKey → last pass
}

func newCooldownGate(db *store.DB, logger *slog.Logger, clock func() time.Time) *cooldownGate {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = time.Now
	}
	return &cooldownGate{db: db, clock: clock, logger: logger,
		started: clock().Truncate(time.Millisecond), last: map[string]time.Time{}}
}

func (g *cooldownGate) Name() string         { return "cooldown" }
func (g *cooldownGate) Stage() bellapi.Stage { return bellapi.StagePostRoute }

func (g *cooldownGate) Process(ctx context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() {
		return bellapi.Decision{}, nil
	}
	fs, ok := st.(*State)
	if !ok {
		return bellapi.Decision{}, nil
	}
	rl := fs.Rule()
	if rl == nil {
		return bellapi.Decision{}, nil
	}
	window := time.Duration(rl.CooldownSeconds) * time.Second
	now := g.clock()
	key := cooldownKey(rl.ID, ev)

	g.mu.Lock()
	if t, seen := g.last[key]; seen && now.Sub(t) < window {
		g.mu.Unlock()
		return g.dropOrDefer(ctx, ev, rl, t.Add(window),
			fmt.Sprintf("cooldown %s of %s (ref)", now.Sub(t).Truncate(time.Second), window))
	}
	g.mu.Unlock()

	// restart path: rule-level persisted anchor left by a previous run
	if g.db != nil {
		anchor, err := g.db.RuleLastTriggered(ctx, rl.ID)
		if err != nil {
			g.logger.Warn("cooldown anchor read failed, failing open", "rule", rl.Name, "err", err)
		} else if !anchor.IsZero() && anchor.Before(g.started) && now.Sub(anchor) < window {
			return g.dropOrDefer(ctx, ev, rl, anchor.Add(window),
				fmt.Sprintf("cooldown %s of %s (restart anchor)", now.Sub(anchor).Truncate(time.Second), window))
		}
	}
	return bellapi.Decision{}, nil
}

// dropOrDefer settles a firing that landed inside a cooldown window; what
// the user last saw for its dedup key decides. Last seen RESOLVED: this
// firing re-opens the alert — a state change nobody has been told about —
// so it is held until windowEnd instead of eaten. Last seen firing (a
// repeat) or never shown (anti-flap across keys): a plain drop. Lookup or
// persist failures fail open — the event passes now (a broken gate must
// not silently eat alerts).
func (g *cooldownGate) dropOrDefer(ctx context.Context, ev *bellapi.Event, rl *rule.Rule, windowEnd time.Time, reason string) (bellapi.Decision, error) {
	if g.db == nil {
		return bellapi.Decision{Drop: true, Reason: reason}, nil
	}
	seen, err := g.db.LastNotifiedState(ctx, ev.DedupKey)
	if err != nil {
		g.logger.Warn("cooldown state lookup failed, failing open", "dedup_key", ev.DedupKey, "err", err)
		return bellapi.Decision{}, nil
	}
	if seen != store.NotifiedResolved {
		return bellapi.Decision{Drop: true, Reason: reason}, nil
	}
	if err := g.db.UpsertCooldownDeferral(ctx, store.CooldownDeferral{
		DedupKey: ev.DedupKey, EventID: ev.ID, RuleID: rl.ID, DueAt: windowEnd,
	}); err != nil {
		g.logger.Warn("cooldown deferral persist failed, failing open", "dedup_key", ev.DedupKey, "err", err)
		return bellapi.Decision{}, nil
	}
	metrics.CooldownDeferrals.WithLabelValues("deferred").Inc()
	return bellapi.Decision{Drop: true,
		Reason: reason + ", re-opened after resolve: deferred until " + windowEnd.Format(time.TimeOnly)}, nil
}

// cooldownKey is the in-process accounting unit: rule × source × ref.
func cooldownKey(ruleID int64, ev *bellapi.Event) string {
	return fmt.Sprintf("%d|%s|%s", ruleID, ev.Source, ev.SourceRef)
}

// MarkPassed records a pass so subsequent events of the same rule ×
// source × ref are throttled without touching the database (the runner
// also persists the rule-level anchor separately).
func (g *cooldownGate) MarkPassed(ruleID int64, ev *bellapi.Event, at time.Time) {
	g.mu.Lock()
	g.last[cooldownKey(ruleID, ev)] = at
	g.mu.Unlock()
}

// ── sustained-N filter (L0, gate 0.5) ──────────────────────────────────

// persistFilterGate requires N occurrences of a dedup key within its window
// before warning-or-lower events may notify (single-sample glitches never
// page anyone). error/critical always pass.
type persistFilterGate struct {
	window time.Duration
	defltN int
	clock  func() time.Time
}

func newPersistFilter(window time.Duration, defltN int, clock func() time.Time) *persistFilterGate {
	if window <= 0 {
		window = 10 * time.Minute
	}
	if defltN <= 0 {
		defltN = 1
	}
	if clock == nil {
		clock = time.Now
	}
	return &persistFilterGate{window: window, defltN: defltN, clock: clock}
}

func (g *persistFilterGate) Name() string         { return "persist_filter" }
func (g *persistFilterGate) Stage() bellapi.Stage { return bellapi.StagePostRoute }

func (g *persistFilterGate) Process(_ context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if ev.IsResolved() || bellapi.SeverityRank(ev.Severity) > bellapi.SeverityRank(bellapi.SeverityWarning) {
		return bellapi.Decision{}, nil
	}
	n := g.defltN
	if fs, ok := st.(*State); ok {
		if rl := fs.Rule(); rl != nil && rl.PersistFilter > 0 {
			n = rl.PersistFilter
		}
	}
	count := len(st.RecentEvents(ev.DedupKey, g.window))
	if count < n {
		return bellapi.Decision{Drop: true, Reason: fmt.Sprintf("persist_filter %d/%d", count, n)}, nil
	}
	return bellapi.Decision{}, nil
}
