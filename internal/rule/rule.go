// Package rule implements routing: a Match selector per rule plus Pick,
// which resolves the single best rule for an event (lowest priority value,
// then lowest id). Pure functions, table-testable (docs/pipeline.md §M3).
package rule

import (
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Match selects events. Empty fields match anything; tags match as a subset
// (every selector tag must equal the event tag).
type Match struct {
	Source      string            `json:"source,omitempty"`
	Type        string            `json:"type,omitempty"`
	SeverityGte string            `json:"severity_gte,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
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
	PersistFilter        int // L0 sustained-N filter; 0 = default 3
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
