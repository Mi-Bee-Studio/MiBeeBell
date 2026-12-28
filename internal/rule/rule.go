// Package rule implements routing: a Match selector per rule plus Pick,
// which resolves the single best rule for an event (lowest priority value,
// then lowest id). Pure functions, table-testable (docs/pipeline.md §M3).
package rule

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Match selects events. Empty fields match anything; tags match as a subset
// (every selector tag must equal the event tag); Expr (expr.go) adds a
// boolean condition ANDed with the rest. Rules and silences share this type.
type Match struct {
	Source      string            `json:"source,omitempty" yaml:"source,omitempty"`
	Type        string            `json:"type,omitempty" yaml:"type,omitempty"`
	SeverityGte string            `json:"severity_gte,omitempty" yaml:"severity_gte,omitempty"`
	Tags        map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Expr        string            `json:"expr,omitempty" yaml:"expr,omitempty"`
}

// ExprGuardTag is a reserved tag key written into the serialized tag set of
// every selector that carries an expression. Builds predating Match.Expr
// drop the unknown "expr" key but still enforce tags, so they see an
// impossible tag requirement and match nothing — failing closed instead of
// silently widening the selector. That matters for mesh silence sync during
// a rolling upgrade (an expression-only silence would otherwise become a
// global silence on older peers) and for a binary downgrade reading newer
// rows. Current builds strip the guard on decode while the expression is
// present; a guard whose expression was lost (round-tripped through an
// older build) is kept, so that selector stays closed everywhere.
const ExprGuardTag = "__bell_expr__"

type plainMatch Match

// MarshalJSON adds ExprGuardTag when the selector has an expression.
func (m Match) MarshalJSON() ([]byte, error) {
	p := plainMatch(m)
	if strings.TrimSpace(m.Expr) != "" {
		p.Tags = make(map[string]string, len(m.Tags)+1)
		maps.Copy(p.Tags, m.Tags)
		p.Tags[ExprGuardTag] = "1"
	}
	return json.Marshal(p)
}

// UnmarshalJSON strips ExprGuardTag again, unless the expression it guards
// is missing.
func (m *Match) UnmarshalJSON(b []byte) error {
	var p plainMatch
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if _, ok := p.Tags[ExprGuardTag]; ok && strings.TrimSpace(p.Expr) != "" {
		delete(p.Tags, ExprGuardTag)
		if len(p.Tags) == 0 {
			p.Tags = nil
		}
	}
	*m = Match(p)
	return nil
}

// Validate reports selector mistakes the matcher would otherwise swallow
// silently: an unknown severity_gte (ranks 0, so it would match every
// severity) or an expression that does not compile (*ExprError — such a
// selector never matches).
func (m Match) Validate() error {
	if m.SeverityGte != "" && bellapi.SeverityRank(m.SeverityGte) == 0 {
		return fmt.Errorf("unknown severity_gte %q (info|warning|error|critical)", m.SeverityGte)
	}
	if strings.TrimSpace(m.Expr) != "" {
		if _, err := Compile(m.Expr); err != nil {
			return err
		}
	}
	return nil
}

// exprCacheMax bounds the compiled-expression cache. Expressions come from
// admin-edited rules and silences, so the working set is small; on overflow
// the cache simply starts over.
const exprCacheMax = 256

type cachedExpr struct {
	x   *Expr
	err error
}

var exprCache = struct {
	sync.RWMutex
	m map[string]cachedExpr
}{m: map[string]cachedExpr{}}

// compileCached compiles src once per process (failures included, so a
// broken stored expression is not re-parsed for every event).
func compileCached(src string) (*Expr, error) {
	exprCache.RLock()
	c, ok := exprCache.m[src]
	exprCache.RUnlock()
	if ok {
		return c.x, c.err
	}
	x, err := Compile(src)
	exprCache.Lock()
	if len(exprCache.m) >= exprCacheMax {
		clear(exprCache.m)
	}
	exprCache.m[src] = cachedExpr{x: x, err: err}
	exprCache.Unlock()
	return x, err
}

// Rule is the persisted routing rule (store round-trips the JSON fields).
type Rule struct {
	ID                   int64
	Name                 string
	Match                Match
	Channels             []string
	CooldownSeconds      int
	DedupSeconds         int
	EscalateAfterSeconds int // 0 = no escalation
	EscalateTo           []string
	PersistFilter        int // L0 sustained-N filter; 0 = default 1 (v0.3 unified)
	NotifyResolved       bool
	Enabled              bool
	Priority             int // lower wins; ties break by lower ID
}

// Matches reports whether the selector accepts the event.
func (m Match) Matches(ev *bellapi.Event) bool {
	if m.Source != "" && m.Source != ev.Source {
		return false
	}
	if m.Type != "" && m.Type != ev.Type {
		return false
	}
	if m.SeverityGte != "" && bellapi.SeverityRank(ev.Severity) < bellapi.SeverityRank(m.SeverityGte) {
		return false
	}
	for k, v := range m.Tags {
		if ev.Tags[k] != v {
			return false
		}
	}
	if strings.TrimSpace(m.Expr) != "" {
		x, err := compileCached(m.Expr)
		if err != nil || !x.Eval(ev) {
			return false // fail closed: a broken expression must never widen routing or silencing
		}
	}
	return true
}

// Pick returns the best enabled rule matching ev, or nil.
func Pick(rules []Rule, ev *bellapi.Event) *Rule {
	var best *Rule
	for i := range rules {
		r := &rules[i]
		if !r.Enabled || !r.Match.Matches(ev) {
			continue
		}
		if best == nil || r.Priority < best.Priority ||
			(r.Priority == best.Priority && r.ID < best.ID) {
			best = r
		}
	}
	return best
}
