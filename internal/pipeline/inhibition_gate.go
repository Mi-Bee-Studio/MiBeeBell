package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// inhibitionGate implements explicit causal suppression (#130): while an
// event matching a rule's source_match + triggers_on is active, events
// matching suppress_match from the same source are dropped and audited.
// Recovery of the trigger (same source + dedup_key) releases the window;
// expires_after_s bounds it even when no recovery arrives.
//
// Like every L0 gate it fails open: a lookup error lets the event pass.
type inhibitionGate struct {
	db     *store.DB
	logger *slog.Logger
	clock  func() time.Time

	mu      sync.Mutex
	rules   []store.InhibitionRule
	rulesAt time.Time
}

func newInhibitionGate(db *store.DB, logger *slog.Logger, clock func() time.Time) *inhibitionGate {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = time.Now
	}
	return &inhibitionGate{db: db, logger: logger, clock: clock}
}

func (g *inhibitionGate) Name() string         { return "inhibition" }
func (g *inhibitionGate) Stage() bellapi.Stage { return bellapi.StagePostRoute }

func (g *inhibitionGate) load(ctx context.Context) []store.InhibitionRule {
	if g.db == nil {
		return nil
	}
	g.mu.Lock()
	if !g.rulesAt.IsZero() && g.clock().Sub(g.rulesAt) < 5*time.Second {
		out := g.rules
		g.mu.Unlock()
		return out
	}
	g.mu.Unlock()
	rules, err := g.db.ListInhibitionRules(ctx)
	if err != nil {
		g.logger.Warn("inhibition rules lookup failed, failing open", "err", err)
		return nil
	}
	g.mu.Lock()
	g.rules, g.rulesAt = rules, g.clock()
	g.mu.Unlock()
	return rules
}

func (g *inhibitionGate) Process(ctx context.Context, ev *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	if g.db == nil {
		return bellapi.Decision{}, nil
	}
	// Recovery closes the trigger's suppression window (same source+key).
	if ev.IsResolved() {
		if err := g.db.ClearInhibitionByTrigger(ctx, ev.Source, ev.DedupKey); err != nil {
			g.logger.Warn("inhibition clear failed", "err", err)
		}
		return bellapi.Decision{}, nil
	}
	rules := g.load(ctx)
	if len(rules) == 0 {
		return bellapi.Decision{}, nil
	}
	now := g.clock()
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if r.SourceMatch.Matches(ev) && r.TriggersOn.Matches(ev) {
			exp := now.Add(time.Duration(r.ExpiresAfterS) * time.Second).UnixMilli()
			if err := g.db.UpsertInhibitionState(ctx, store.InhibitionState{
				RuleID: r.ID, Source: ev.Source, TriggerDedupKey: ev.DedupKey,
				ActivatedAt: now.UnixMilli(), ExpiresAt: exp,
			}); err != nil {
				g.logger.Warn("inhibition arm failed", "rule", r.Name, "err", err)
			}
		}
		if !r.SourceMatch.Matches(ev) || !r.SuppressMatch.Matches(ev) {
			continue
		}
		active, err := g.db.ActiveInhibition(ctx, r.ID, ev.Source, now.UnixMilli())
		if err != nil {
			g.logger.Warn("inhibition state lookup failed, failing open", "rule", r.Name, "err", err)
			continue
		}
		if active == nil || active.TriggerDedupKey == ev.DedupKey {
			continue
		}
		reason := fmt.Sprintf("inhibited by %s (trigger %s)", r.Name, active.TriggerDedupKey)
		// Audit the suppressed event; the event row itself is already in the
		// events table (never silently discarded).
		_ = g.db.InsertInhibitionAudit(ctx, store.InhibitionAudit{
			RuleID: r.ID, RuleName: r.Name, Source: ev.Source,
			TriggerDedupKey: active.TriggerDedupKey, SuppressedEventID: ev.ID,
			SuppressedDedupKey: ev.DedupKey, Reason: reason, CreatedAt: now.UnixMilli(),
		})
		return bellapi.Decision{Drop: true, Reason: reason}, nil
	}
	return bellapi.Decision{}, nil
}
