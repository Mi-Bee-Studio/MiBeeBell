package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/render"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/telemetry"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Default chain order (ADR-028: the config may append, never remove the
// built-in gates — see docs/extensibility.md §3).
var (
	defaultPreRoute    = []string{"ewma_tagger"}
	defaultPostRoute   = []string{"silence", "persist_filter", "dedup", "cooldown"}
	defaultPreDispatch = []string{"simagg", "common_cause", "dependency_suppress", "enrich"}
)

// Runner drives one event through the chain and creates the notification
// (and escalation timer) when everything passes.
type Runner struct {
	store    *store.DB
	logger   *slog.Logger
	lang     string
	clock    func() time.Time
	state    *State
	esc      *Service
	onNotify func(ctx context.Context, n *store.Notification, ev *bellapi.Event, r *rule.Rule)

	ruleMu    sync.Mutex
	rules     []rule.Rule
	rulesAt   time.Time
	rulesTTL  time.Duration
	silences  func(ctx context.Context) ([]store.Silence, error)
	gates     map[string]*AIGate // ADR-036 AI pipeline interventions (may be inert)
	preRoute  []string
	postRoute []string
	preDispt  []string
	procs     map[string]bellapi.Processor
	cooldown  *cooldownGate
	dedup     *dedupGate
	budget    time.Duration // per deferred delivery (Config.EventBudget)

	// runMu serializes Handle and deferred deliveries: the gates share the
	// per-run State (the current rule), so two pipeline runs must never
	// interleave — the bus consumer and the deferral sweep both take it.
	runMu sync.Mutex
}

// Config assembles the Runner.
type Config struct {
	Store       *store.DB
	Logger      *slog.Logger
	Lang        string
	Clock       func() time.Time
	Esc         *Service
	OnNotify    func(ctx context.Context, n *store.Notification, ev *bellapi.Event, r *rule.Rule)
	Silences    func(ctx context.Context) ([]store.Silence, error)
	RulesTTL    time.Duration
	PreRoute    []string
	PostRoute   []string
	PreDispatch []string
	AI          AIConfig
	// Gates wires the ADR-036 controlled AI pipeline interventions (high
	// risk, all off by default). GateAnalyzer is the tier-1 decision backend
	// (embedded model or remote laya-serve) the gates ask; the hub audits
	// each decision as an ai_gate SSE event. A nil hub keeps decisions in
	// stats/metrics only.
	Gates        config.AIGates
	GateAnalyzer bellapi.Analyzer
	GateMinConf  float64 // 0 = ADR-036 default 0.8
	GateHub      GateHub
	// EventBudget caps one deferred delivery (main passes the same
	// per-event ceiling the bus sink applies to Handle); 0 = unbounded.
	EventBudget time.Duration
}

// NewRunner builds a Runner with the default chain.
func NewRunner(cfg Config) *Runner {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	lang := cfg.Lang
	if lang == "" {
		lang = "zh-CN"
	}
	silences := cfg.Silences
	if silences == nil && cfg.Store != nil {
		s := cfg.Store
		silences = func(ctx context.Context) ([]store.Silence, error) { return s.ListSilences(ctx) }
	}
	ttl := cfg.RulesTTL
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	pre := cfg.PreRoute
	if pre == nil {
		pre = defaultPreRoute
	}
	post := cfg.PostRoute
	if post == nil {
		post = defaultPostRoute
	}
	pred := cfg.PreDispatch
	if pred == nil {
		pred = defaultPreDispatch
	}

	// Build this runner's gate instances (the global registry only
	// enumerates them for /api/v1/extensions; lookups prefer local ones so
	// multiple runners with different clocks coexist in tests).
	silenceGate := newSilenceGate(silences, logger, clock)
	cooldownGate := newCooldownGate(cfg.Store, logger, clock)
	dedupGate := newDedupGate(cfg.Store, clock)
	procs := map[string]bellapi.Processor{
		"ewma_tagger":         newEWMATagger(0.3, clock),
		"silence":             silenceGate,
		"persist_filter":      newPersistFilter(10*time.Minute, 3, clock),
		"dedup":               dedupGate,
		"cooldown":            cooldownGate,
		"simagg":              newSimAgg(time.Minute, 0.85),
		"common_cause":        newCommonCause(time.Minute, 3),
		"dependency_suppress": newDependencySuppress(5 * time.Minute),
		"enrich":              newEnrichGate(cfg.AI),
	}

	// ADR-036 AI pipeline gates: registered always (stats surface on
	// /ai/status) but inert unless ai.gates enables them. Suppress sits on
	// post_route (after silence/dedup/cooldown); aggregate and dispatch on
	// pre_dispatch, ahead of the enrich gate.
	gateHub := cfg.GateHub
	mkGate := func(action, name string, chain *[]string) *AIGate {
		gc := cfg.Gates
		if cfg.GateMinConf > 0 {
			gc.MinConfidence = cfg.GateMinConf
		}
		g := NewAIGate(action, gc, cfg.GateAnalyzer, gateHub)
		procs[name] = g
		*chain = append(*chain, name)
		return g
	}
	suppressGate := mkGate("suppress", "ai_gate_suppress", &post)
	aggregateGate := mkGate("aggregate", "ai_gate_aggregate", &pred)
	dispatchGate := mkGate("dispatch", "ai_gate_dispatch", &pred)
	runnerGates := map[string]*AIGate{
		"suppress": suppressGate, "aggregate": aggregateGate, "dispatch": dispatchGate,
	}

	for _, p := range procs {
		RegisterIfAbsent(p)
	}

	return &Runner{
		store: cfg.Store, logger: logger, lang: lang, clock: clock,
		state: NewState(clock), esc: cfg.Esc, onNotify: cfg.OnNotify,
		rulesTTL: ttl, silences: silences, gates: runnerGates,
		preRoute: pre, postRoute: post, preDispt: pred,
		procs: procs, cooldown: cooldownGate, dedup: dedupGate, budget: cfg.EventBudget,
	}
}

// State exposes the shared state (tests and future processors).
func (r *Runner) State() *State { return r.state }

// AIStatus exposes the enrich gate's health snapshot for
// GET /api/v1/ai/status (nil-safe: empty snapshot when AI is not mounted).
func (r *Runner) AIStatus() AIStatusSnapshot {
	snap := AIStatusSnapshot{}
	if eg, ok := r.procs["enrich"].(*enrichGate); ok {
		snap = eg.Status()
	}
	if gates := r.GatesStatus(); len(gates) > 0 {
		snap.Gates = gates // ADR-036 live intervention stats
	}
	return snap
}

// GatesStatus exposes the ADR-036 AI pipeline-gate live counters (shadow
// and executed decisions alike) for /ai/status and the flow-graph node.
func (r *Runner) GatesStatus() map[string]GateStatus {
	out := make(map[string]GateStatus, len(r.gates))
	for action, g := range r.gates {
		s := g.Stats()
		out[action] = GateStatus{
			Enabled: g.cfg.Enabled && g.armed(action), Shadow: g.cfg.Shadow,
			Suppress: s.Suppressed, Aggregate: s.Aggregated, FastLane: s.FastLane,
			Passed: s.Passed, Shadowed: s.Shadowed, Errors: s.Errors,
		}
	}
	return out
}

// armed reports whether this gate's own switch is on (the master switch is
// checked in active(); the per-action arm state is what the UI shows).
func (g *AIGate) armed(action string) bool {
	switch action {
	case "suppress":
		return g.cfg.Suppress
	case "aggregate":
		return g.cfg.Aggregate
	case "dispatch":
		return g.cfg.Dispatch
	}
	return false
}

// GatesConfig returns the live gate switches (the settings UI and the AI
// node tooltip show what is actually armed, shadow or executed).
func (r *Runner) GatesConfig() config.AIGates {
	if g, ok := r.gates["suppress"]; ok {
		return g.cfg
	}
	return config.AIGates{}
}

// Handle processes one event. It must not panic: recovery falls back to a
// degraded-mode notification (pipeline failure must not swallow alerts).
func (r *Runner) Handle(ctx context.Context, ev *bellapi.Event) {
	r.runMu.Lock()
	defer r.runMu.Unlock()

	// one span per event (ADR-033): the whole gate chain + notify/dispatch
	// tree hangs off it; noop when OTel is disabled.
	ctx, span := otel.Tracer("mibee-bell/pipeline").Start(ctx, "bell.pipeline",
		trace.WithAttributes(
			attribute.String("bell.event_id", ev.ID),
			attribute.String("bell.source", ev.Source),
			attribute.String("bell.type", ev.Type),
			attribute.String("bell.severity", ev.Severity),
			attribute.String("bell.dedup_key", ev.DedupKey),
		))
	defer span.End()

	defer func() {
		if p := recover(); p != nil {
			r.logger.Error("pipeline panic, falling back to degraded notify",
				"event_id", ev.ID, "panic", p)
			span.SetAttributes(attribute.Bool("bell.degraded_notify", true))
			r.degradedNotify(ctx, ev)
		}
	}()

	r.state.Append(ev)

	for _, name := range r.preRoute {
		if drop := r.runProcessor(ctx, name, ev); drop {
			return
		}
	}

	// A recovery closes the occurrence unconditionally — before any rule
	// lookup: a resolved decoder marks the event info, so severity-filtered
	// rules would otherwise skip cleanup (escalation timers, held re-opening,
	// dedup window) and the all-clear entirely (#107).
	var (
		rl          *rule.Rule
		recSeverity string
	)
	if ev.IsResolved() {
		r.cancelResolved(ctx, ev)
		rl, recSeverity = r.resolvedPair(ctx, ev)
	} else {
		rl = r.pickRule(ctx, ev)
	}
	if rl == nil {
		span.SetAttributes(attribute.String("bell.rule", "(none)"))
		return // no rule: event stays recorded, no notification (by design)
	}
	r.state.SetRule(rl)
	span.SetAttributes(attribute.String("bell.rule", rl.Name))

	if ev.IsResolved() {
		r.handleResolved(ctx, ev, rl, recSeverity)
		return
	}

	for _, name := range r.postRoute {
		if drop := r.runProcessor(ctx, name, ev); drop {
			return
		}
	}
	for _, name := range r.preDispt {
		if drop := r.runProcessor(ctx, name, ev); drop {
			return
		}
	}

	r.pass(ctx, ev, rl)
}

// pass is the tail every surviving event shares: record the cooldown pass
// (persisted rule-level anchor + in-process per-key memory), then create
// the notification.
func (r *Runner) pass(ctx context.Context, ev *bellapi.Event, rl *rule.Rule) {
	if r.store != nil {
		if err := r.store.UpdateRuleLastTriggered(ctx, rl.ID, r.clock()); err != nil {
			r.logger.Warn("cooldown anchor persist failed", "rule", rl.Name, "err", err)
		}
	}
	if r.cooldown != nil {
		r.cooldown.MarkPassed(rl.ID, ev, r.clock())
	}

	r.notify(ctx, ev, rl, false, "")
}

// runProcessor executes one named processor and reports whether the event
// was dropped. Local instances win over the global registry; a missing name
// or a panicking processor skips that stage; gates fail open (a broken gate
// must not silently eat alerts).
func (r *Runner) runProcessor(ctx context.Context, name string, ev *bellapi.Event) (dropped bool) {
	p, ok := r.procs[name]
	if !ok {
		p, ok = Lookup(name)
	}
	if !ok {
		r.logger.Warn("processor not registered, skipping", "name", name)
		return false
	}
	gctx, span := otel.Tracer("mibee-bell/pipeline").Start(ctx, "bell.gate",
		trace.WithAttributes(attribute.String("bell.gate", name)))
	var (
		d   bellapi.Decision
		err error
	)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				r.logger.Error("processor panic, skipping it", "name", name, "panic", rec)
				err = fmt.Errorf("processor %s panicked", name)
				d = bellapi.Decision{}
			}
		}()
		d, err = p.Process(gctx, ev, r.state)
	}()
	span.End()
	if err != nil {
		r.logger.Warn("processor error, continuing chain", "name", name, "err", err)
		span.SetAttributes(attribute.String("bell.gate.result", "error:"+err.Error()))
		return false
	}
	if d.Drop {
		r.logger.Info("event dropped by gate", "gate", name, "reason", d.Reason, "event_id", ev.ID)
		span.SetAttributes(attribute.Bool("bell.gate.drop", true), attribute.String("bell.gate.reason", d.Reason))
	}
	return d.Drop
}

func (r *Runner) reloadRules(ctx context.Context) []rule.Rule {
	if r.store == nil {
		return nil
	}
	r.ruleMu.Lock()
	if r.clock().Sub(r.rulesAt) > r.rulesTTL {
		rules, err := r.store.ListRules(ctx)
		if err != nil {
			r.logger.Warn("reload rules failed, using cache", "err", err)
		} else {
			r.rules = rules
			r.rulesAt = r.clock()
		}
	}
	cached := r.rules
	r.ruleMu.Unlock()
	return cached
}

func (r *Runner) pickRule(ctx context.Context, ev *bellapi.Event) *rule.Rule {
	rules := r.reloadRules(ctx)
	if rules == nil {
		return nil
	}
	return rule.Pick(rules, ev)
}

// ruleByID resolves a persisted rule id through the same TTL cache pickRule
// uses; nil when the rule was deleted.
func (r *Runner) ruleByID(ctx context.Context, id int64) *rule.Rule {
	if id <= 0 {
		return nil
	}
	rules := r.reloadRules(ctx)
	for i := range rules {
		if rules[i].ID == id {
			rl := rules[i]
			return &rl
		}
	}
	return nil
}

// cancelResolved applies the unconditional effects of a recovery before any
// rule lookup: forget the dedup merge window, cancel pending escalation
// timers and any held cooldown re-opening for the key.
func (r *Runner) cancelResolved(ctx context.Context, ev *bellapi.Event) {
	if r.dedup != nil {
		r.dedup.Forget(ev.DedupKey)
	}
	if r.store == nil {
		return
	}
	if n, err := r.store.CancelEscalationsByKey(ctx, ev.DedupKey); err != nil {
		r.logger.Warn("cancel escalations failed", "dedup_key", ev.DedupKey, "err", err)
	} else if n > 0 {
		r.logger.Info("escalations cancelled by resolve", "dedup_key", ev.DedupKey, "count", n)
	}
	if ok, err := r.store.CancelCooldownDeferral(ctx, ev.DedupKey); err != nil {
		r.logger.Warn("cancel cooldown deferral failed", "dedup_key", ev.DedupKey, "err", err)
	} else if ok {
		metrics.CooldownDeferrals.WithLabelValues("cancelled").Inc()
		r.logger.Info("deferred re-opening cancelled by resolve", "dedup_key", ev.DedupKey)
	}
}

// resolvedPair picks a recovery's rule and severity by pairing dedup_key
// with the newest firing notification of the same key: its rule decides
// NotifyResolved and the escalate_to all-clear targets, and its original
// severity is kept on the recovery notification (docs/api.md §3). Falls back
// to matching the recovery event itself when no firing pair exists.
func (r *Runner) resolvedPair(ctx context.Context, ev *bellapi.Event) (*rule.Rule, string) {
	if r.store != nil {
		pair, err := r.store.LastFiringPair(ctx, ev.DedupKey)
		if err != nil {
			r.logger.Warn("resolve pairing lookup failed", "dedup_key", ev.DedupKey, "err", err)
		} else if pair != nil {
			if rl := r.ruleByID(ctx, pair.RuleID); rl != nil {
				return rl, pair.Severity
			}
			return r.pickRule(ctx, ev), pair.Severity
		}
	}
	return r.pickRule(ctx, ev), ""
}

// handleResolved: resolved events bypass dedup/cooldown (design §2.3), and
// only pass the silence gate. Cancellation and pairing happen in Handle
// before rule lookup.
func (r *Runner) handleResolved(ctx context.Context, ev *bellapi.Event, rl *rule.Rule, severity string) {
	if !rl.NotifyResolved {
		return
	}
	if drop := r.runProcessor(ctx, "silence", ev); drop {
		return
	}
	r.notify(ctx, ev, rl, false, severity)
}

// ── cooldown deferrals (re-opened alerts held until the window ends) ───

// DeferredSweepInterval is how often RunDeferred looks for due cooldown
// deferrals: a held re-opening reaches the channels at most this long
// after its window ends.
const DeferredSweepInterval = 15 * time.Second

// deferredBatch bounds one sweep; the next tick picks up the rest.
const deferredBatch = 50

// RunDeferred sweeps due cooldown deferrals every interval until ctx is
// done (main runs it next to the escalation sweeper).
func (r *Runner) RunDeferred(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DeferredSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.SweepDeferred(ctx); err != nil {
				r.logger.Warn("cooldown deferral sweep failed", "err", err)
			}
		}
	}
}

// SweepDeferred delivers every cooldown deferral that is due once.
func (r *Runner) SweepDeferred(ctx context.Context) error {
	if r.store == nil {
		return nil
	}
	due, err := r.store.DueCooldownDeferrals(ctx, r.clock(), deferredBatch)
	if err != nil {
		return err
	}
	for _, d := range due {
		r.deliverDeferred(ctx, d)
	}
	return nil
}

// deliverDeferred resumes a held re-opening where the cooldown stopped it:
// the silence gate is consulted again (a maintenance window may have begun
// meanwhile), then the stages chained after the cooldown and pre-dispatch
// run exactly as for a live event. The rule is picked afresh — edits made
// during the window apply. Serialized with Handle (runMu). The delivery is
// detached from the sweep's cancellation: once claimed (row deleted) it
// must finish even if shutdown begins, bounded only by the event budget.
func (r *Runner) deliverDeferred(ctx context.Context, d store.CooldownDeferral) {
	r.runMu.Lock()
	defer r.runMu.Unlock()

	ctx = context.WithoutCancel(ctx)
	if r.budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.budget)
		defer cancel()
	}
	ctx, span := otel.Tracer("mibee-bell/pipeline").Start(ctx, "bell.pipeline.deferred",
		trace.WithAttributes(
			attribute.String("bell.event_id", d.EventID),
			attribute.String("bell.dedup_key", d.DedupKey),
		))
	defer span.End()

	// claim first: a resolve may have cancelled it, or a newer firing of the
	// key replaced the event (the next sweep delivers that one instead)
	claimed, err := r.store.ClaimCooldownDeferral(ctx, d.DedupKey, d.EventID)
	if err != nil {
		r.logger.Warn("claim cooldown deferral failed, retrying next sweep", "dedup_key", d.DedupKey, "err", err)
		return
	}
	if !claimed {
		return
	}
	discard := func(why string) {
		metrics.CooldownDeferrals.WithLabelValues("discarded").Inc()
		r.logger.Info("deferred re-opening discarded", "dedup_key", d.DedupKey, "event_id", d.EventID, "reason", why)
	}
	ev, err := r.store.GetEvent(ctx, d.EventID)
	if err != nil {
		discard("event gone: " + err.Error())
		return
	}

	defer func() {
		if p := recover(); p != nil {
			r.logger.Error("deferred delivery panic, falling back to degraded notify",
				"event_id", ev.ID, "panic", p)
			r.degradedNotify(ctx, ev)
		}
	}()

	if seen, err := r.store.LastNotifiedState(ctx, d.DedupKey); err == nil && seen == store.NotifiedFiring {
		discard("already shown firing")
		return
	}
	rl := r.pickRule(ctx, ev)
	if rl == nil {
		discard("no rule matches any more")
		return
	}
	r.state.SetRule(rl)
	span.SetAttributes(attribute.String("bell.rule", rl.Name))
	if r.runProcessor(ctx, "silence", ev) {
		discard("silenced")
		return
	}
	for _, name := range r.stagesAfterCooldown() {
		if r.runProcessor(ctx, name, ev) {
			discard("dropped by " + name)
			return
		}
	}
	for _, name := range r.preDispt {
		if r.runProcessor(ctx, name, ev) {
			discard("dropped by " + name)
			return
		}
	}
	metrics.CooldownDeferrals.WithLabelValues("delivered").Inc()
	r.logger.Info("deferred re-opening delivered", "dedup_key", d.DedupKey, "event_id", ev.ID, "rule", rl.Name)
	r.pass(ctx, ev, rl)
}

// stagesAfterCooldown are the post-route stages a deferred event still
// owes: whatever is chained after the cooldown gate (ADR-028 appends — AI
// suppress, post_route http_enrich instances).
func (r *Runner) stagesAfterCooldown() []string {
	for i, name := range r.postRoute {
		if name == "cooldown" {
			return r.postRoute[i+1:]
		}
	}
	return nil
}

// notifyLang resolves the notification language: the sender's envelope
// `lang` wins (normalized against the template matrix — anything unknown
// falls back to the product default zh-CN), an unset lang uses the global
// render.default_lang.
func notifyLang(eventLang, global string) string {
	if eventLang == "" {
		return global
	}
	return render.NormalizeLang(eventLang)
}

func (r *Runner) notify(ctx context.Context, ev *bellapi.Event, rl *rule.Rule, escalated bool, severityOverride string) {
	severity := ev.Severity
	if severityOverride != "" {
		severity = severityOverride
	}
	n := &store.Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID,
		Severity: severity, Title: ev.Title, Body: ev.Body,
		Lang: notifyLang(ev.Lang, r.lang), Escalated: escalated,
		SnapshotURL: ev.SnapshotURL, Source: ev.Source, SourceRef: ev.SourceRef,
		AIStatus:  ev.Tags["ai_degraded"], // ADR-032 annotation, "" when healthy
		TraceID:   telemetry.TraceID(ctx), // ADR-033 trace correlation
		CreatedAt: r.clock(),              // pipeline clock: same timeline as the gate windows
		Resolved:  ev.IsResolved(),
	}
	if rl != nil {
		n.RuleID = rl.ID
	}
	if r.store != nil {
		if err := r.store.InsertNotification(ctx, n); err != nil {
			r.logger.Error("insert notification failed", "event_id", ev.ID, "err", err)
			return
		}
	}
	// resolved events never schedule escalations (they cancel them)
	if r.esc != nil && rl != nil && rl.EscalateAfterSeconds > 0 && !ev.IsResolved() &&
		bellapi.SeverityRank(ev.Severity) >= bellapi.SeverityRank(bellapi.SeverityError) {
		if err := r.esc.Schedule(ctx, n.ID, ev.DedupKey, time.Duration(rl.EscalateAfterSeconds)*time.Second); err != nil {
			r.logger.Warn("schedule escalation failed", "event_id", ev.ID, "err", err)
		}
	}
	if r.onNotify != nil {
		r.onNotify(ctx, n, ev, rl)
	}
}

// degradedNotify is the panic fallback: straight notification, no gates.
func (r *Runner) degradedNotify(ctx context.Context, ev *bellapi.Event) {
	n := &store.Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID,
		Severity:    ev.Severity,
		Title:       "[管道降级] " + ev.Title,
		Body:        fmt.Sprintf("%s\n(pipeline degraded: notification bypassed all gates)\n%s", ev.Body, ev.Source),
		Lang:        r.lang,
		SnapshotURL: ev.SnapshotURL, Source: ev.Source, SourceRef: ev.SourceRef,
		CreatedAt: r.clock(),
		Resolved:  ev.IsResolved(),
	}
	if r.store != nil {
		if err := r.store.InsertNotification(ctx, n); err != nil {
			r.logger.Error("degraded notification insert failed", "err", err)
		}
	}
	if r.onNotify != nil {
		r.onNotify(ctx, n, ev, nil)
	}
}

// DeliveryTargets is the channel list a notification goes to: the rule's
// channels, plus its escalate_to channels when a recovery closes an
// episode that was escalated — whoever was paged must hear the all-clear
// too (an incident channel opened by the escalation would otherwise never
// be resolved). A failed lookup degrades to the rule's channels only.
func DeliveryTargets(ctx context.Context, db *store.DB, ev *bellapi.Event, rl *rule.Rule) []string {
	if rl == nil {
		return nil
	}
	if ev == nil || !ev.IsResolved() || len(rl.EscalateTo) == 0 || db == nil {
		return rl.Channels
	}
	escalated, err := db.LastFiringEscalated(ctx, ev.DedupKey)
	if err != nil || !escalated {
		return rl.Channels
	}
	out := append([]string(nil), rl.Channels...)
	seen := make(map[string]bool, len(out))
	for _, c := range out {
		seen[c] = true
	}
	for _, c := range rl.EscalateTo {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// DefaultChains returns copies of the built-in stage orders. main appends
// config-driven processors (http_enrich) to them — append-only by ADR-028.
func DefaultChains() (pre, post, preDispatch []string) {
	out := make([]string, len(defaultPreRoute))
	copy(out, defaultPreRoute)
	p := make([]string, len(defaultPostRoute))
	copy(p, defaultPostRoute)
	d := make([]string, len(defaultPreDispatch))
	copy(d, defaultPreDispatch)
	return out, p, d
}
