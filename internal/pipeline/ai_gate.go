// ai_gate.go — ADR-036 controlled AI pipeline intervention. HIGH RISK by
// design: unlike the enrich gate (annotate-only), these processors let the
// AI decide whether an event is suppressed / aggregated / dispatched with
// priority. Five safety rails (docs/decisions.md ADR-036):
//
//  1. every switch defaults to false (config ai.gates.*)
//  2. shadow mode (default on) audits decisions without executing them
//  3. the settings UI marks the section high-risk with per-switch warnings
//  4. fail-open: any AI error/timeout/breaker → pass through (runner's
//     fail-open semantics make an AI outage incapable of eating alerts)
//  5. every decision — including shadows — is audited via the hub
//     (`ai_gate` SSE event) and the bell_ai_gate_total metric
package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// GateHub is the slice of the SSE hub the gate needs (auditing without a
// hard dependency on the api package).
type GateHub interface {
	Publish(kind string, payload any)
}

// AIGate is one pipeline-intervention processor. Action names the intervention
// and is mirrored in the config switch (suppress / aggregate / dispatch).
type AIGate struct {
	name     string
	action   string // suppress | aggregate | dispatch
	cfg      config.AIGates
	analyzer bellapi.Analyzer // the tier-1 decision backend (embedded or remote)
	hub      GateHub
	mu       sync.Mutex
	stats    GateStats
}

// GateStats is the live per-action counter set surfaced on /ai/status and
// the flow-graph AI node.
type GateStats struct {
	Suppressed int64 `json:"suppressed"`
	Aggregated int64 `json:"aggregated"`
	FastLane   int64 `json:"fast_lane"`
	Passed     int64 `json:"passed"`
	Shadowed   int64 `json:"shadowed"`
	Errors     int64 `json:"errors"`
}

// NewAIGate builds one intervention processor for the given action
// (suppress | aggregate | dispatch).
func NewAIGate(action string, cfg config.AIGates, analyzer bellapi.Analyzer, hub GateHub) *AIGate {
	return &AIGate{
		name:     "ai_gate_" + action,
		action:   action,
		cfg:      cfg,
		analyzer: analyzer,
		hub:      hub,
	}
}

// Name is the registry identity.
func (g *AIGate) Name() string { return g.name }

// Stage places suppress on post_route (after silence/dedup/cooldown) and
// the others on pre_dispatch, ahead of the enrich gate.
func (g *AIGate) Stage() bellapi.Stage {
	if g.action == "suppress" {
		return bellapi.StagePostRoute
	}
	return bellapi.StagePreDispatch
}

// Stats returns the live per-action counters.
func (g *AIGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Configure hot-reloads the switches (settings API writes then restarts the
// dispatcher; the gate struct is rebuilt with the chain — kept for tests).
func (g *AIGate) Configure(cfg config.AIGates) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = cfg
}

func (g *AIGate) active() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.cfg.Enabled {
		return false
	}
	switch g.action {
	case "suppress":
		return g.cfg.Suppress
	case "aggregate":
		return g.cfg.Aggregate
	case "dispatch":
		return g.cfg.Dispatch
	}
	return false
}

func (g *AIGate) shadow() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.Shadow
}

func (g *AIGate) minConf() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cfg.MinConfidence > 0 {
		return g.cfg.MinConfidence
	}
	return 0.8 // ADR-036: gates demand more certainty than the enrich layer
}

type gateQuestion struct {
	Instructions string
	Criteria     map[string]string
}

func gateQuestionFor(action string) gateQuestion {
	switch action {
	case "suppress":
		return gateQuestion{
			Instructions: "这条告警是真实故障还是误报？（决定是否抑制本条通知——误判会丢失真实告警，不确定时必须选 needs_delivery）",
			Criteria: map[string]string{
				"false_alarm":    "明确误报：光影/树影/雨雪/噪点等环境干扰、重复探针的已知抖动、历史高频自动恢复",
				"needs_delivery": "真实故障、持续异常、无法确认、或任何包含人员的画面——不确定时也选这个",
			},
		}
	case "aggregate":
		return gateQuestion{
			Instructions: "这条告警与最近同源告警是否属于同一件事的重复噪音？（决定是否并入簇——误判会把不同故障混在一起）",
			Criteria: map[string]string{
				"same_cause": "与紧邻的同源告警明显同一原因（同一故障的持续/重试/连锁表现）",
				"distinct":   "原因不同、或无法判断是否同源——不确定时选这个",
			},
		}
	default: // dispatch
		return gateQuestion{
			Instructions: "这条告警需要立即送达（快车道），还是可以按普通队列处理？（影响送达时序，不改变是否送达）",
			Criteria: map[string]string{
				"fast_lane": "影响面大或正在恶化：关键设备离线、疑似入侵、数据丢失",
				"normal":    "常规波动、单点恢复类、历史高频噪音——不确定时选这个",
			},
		}
	}
}

type gateAnswer struct {
	Choice     string
	Confidence float64
}

// ask routes the event through the tier-1 decision analyzer (the same
// backend the enrich layer uses — embedded in-process model or the remote
// laya-serve) and reads the typed triage answer back out of its tags.
// The gate deliberately reuses the analyzer contract instead of speaking
// the wire format itself: one backend serves both layers, and breaker /
// budget accounting stays in one place.
func (g *AIGate) ask(ctx context.Context, ev *bellapi.Event) (gateAnswer, error) {
	if g.analyzer == nil {
		return gateAnswer{}, fmt.Errorf("no decision analyzer configured")
	}
	enr, err := g.analyzer.Analyze(ctx, ev)
	if err != nil {
		return gateAnswer{}, err
	}
	ans := gateAnswer{Choice: enr.Tags["ai_decision"]}
	if ans.Choice == "" || ans.Choice == "abstained" {
		return gateAnswer{}, fmt.Errorf("no gate answer")
	}
	if c := enr.Tags["ai_decision_confidence"]; c != "" {
		_, _ = fmt.Sscanf(c, "%f", &ans.Confidence)
	}
	return ans, nil
}

// hit reports whether the model's choice means "execute this gate's action".
func (g *AIGate) hit(ans gateAnswer) bool {
	if ans.Confidence < g.minConf() {
		return false
	}
	var positives []string
	switch g.action {
	case "suppress":
		positives = []string{"false_alarm"}
	case "aggregate":
		positives = []string{"same_cause"}
	case "dispatch":
		positives = []string{"fast_lane"}
	}
	for _, p := range positives {
		if ans.Choice == p {
			return true
		}
	}
	return false
}

func (g *AIGate) bump(field func(*GateStats)) {
	g.mu.Lock()
	field(&g.stats)
	g.mu.Unlock()
}

// actionBump increments this gate's own action counter (used by shadow mode
// so the would-have-done statistics appear before real enabling).
func (g *AIGate) actionBump(s *GateStats) {
	switch g.action {
	case "suppress":
		s.Suppressed++
	case "aggregate":
		s.Aggregated++
	default:
		s.FastLane++
	}
}

// Process asks the decision analyzer and applies the five safety rails
// (see the file header); fail-open on any analyzer error.
func (g *AIGate) Process(ctx context.Context, ev *bellapi.Event, st bellapi.PipelineState) (bellapi.Decision, error) {
	if !g.active() {
		return bellapi.Decision{}, nil
	}
	ans, err := g.ask(ctx, ev)
	if err != nil {
		// fail-open (rail 4): any AI failure passes through.
		g.bump(func(s *GateStats) { s.Errors++ })
		g.audit(ev, "", 0, "error: "+err.Error(), false)
		return bellapi.Decision{}, nil
	}
	execute := g.hit(ans)
	reason := fmt.Sprintf("ai_gate: %s choice=%s conf=%.2f", g.action, ans.Choice, ans.Confidence)

	if g.shadow() {
		// rail 2: record only — but count the would-be action so the UI can
		// show "AI would have suppressed X / passed Y" before real enabling.
		g.bump(func(s *GateStats) { s.Shadowed++ })
		if execute {
			g.bump(g.actionBump)
		}
		g.audit(ev, ans.Choice, ans.Confidence, reason+" [shadow]", true)
		return bellapi.Decision{}, nil
	}
	if !execute {
		g.bump(func(s *GateStats) { s.Passed++ })
		g.audit(ev, ans.Choice, ans.Confidence, reason+" [pass]", false)
		return bellapi.Decision{}, nil
	}

	switch g.action {
	case "suppress":
		g.bump(func(s *GateStats) { s.Suppressed++ })
		g.audit(ev, ans.Choice, ans.Confidence, reason+" [suppressed]", false)
		return bellapi.Decision{Drop: true, Reason: reason + " [suppressed]"}, nil
	case "aggregate":
		// Merge semantics: fold this occurrence into the nearest same-cause
		// cluster — recorded, counted, and dropped like an L0 merge would.
		g.bump(func(s *GateStats) { s.Aggregated++ })
		if ev.Tags == nil {
			ev.Tags = map[string]string{}
		}
		ev.Tags["ai_aggregated"] = "true"
		g.audit(ev, ans.Choice, ans.Confidence, reason+" [aggregated]", false)
		return bellapi.Decision{Drop: true, Reason: reason + " [aggregated]"}, nil
	default: // dispatch fast-lane: tag + audit (lane consumers: escalation / Scout)
		g.bump(func(s *GateStats) { s.FastLane++ })
		if ev.Tags == nil {
			ev.Tags = map[string]string{}
		}
		ev.Tags["ai_dispatch"] = "fast_lane"
		g.audit(ev, ans.Choice, ans.Confidence, reason+" [fast_lane]", false)
		return bellapi.Decision{}, nil
	}
}

func (g *AIGate) audit(ev *bellapi.Event, choice string, conf float64, reason string, shadow bool) {
	decision := "passed"
	switch {
	case shadow:
		decision = "shadow"
	case strings.Contains(reason, "[suppressed]"):
		decision = "suppressed"
	case strings.Contains(reason, "[aggregated]"):
		decision = "aggregated"
	case strings.Contains(reason, "[fast_lane]"):
		decision = "fast_lane"
	case strings.HasPrefix(reason, "error:"), strings.HasPrefix(reason, "ai_gate: error"):
		decision = "error"
	}
	// rail 5: every decision — shadows included — lands in the metric, hub
	// or no hub (metrics are not conditional on SSE being wired).
	metrics.AIGate.WithLabelValues(g.action, decision).Inc()
	if g.hub == nil {
		return
	}
	g.hub.Publish("ai_gate", map[string]any{
		"action": g.action, "decision": decision, "choice": choice,
		"confidence": conf, "reason": reason, "shadow": shadow,
		"event_id": ev.ID, "source": ev.Source, "dedup_key": ev.DedupKey,
	})
}
