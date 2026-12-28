// Package pipeline implements the Processor chain (ADR-028): the four gates
// and the L0 algorithms are all bellapi.Processor plugins, and the Runner
// drives events through pre_route → routing → post_route → pre_dispatch,
// creating notifications for whatever survives.
package pipeline

import (
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// State is the per-run pipeline state: an in-memory ring of recent events
// (shared across runs, so windows survive between events) plus the rule the
// current event matched. It implements bellapi.PipelineState; internal
// processors downcast to access the richer helpers.
type State struct {
	mu     sync.Mutex
	events []*bellapi.Event // ring, newest last
	max    int
	rule   *rule.Rule
	clock  func() time.Time
}

// NewState builds a shared state (one per Runner, not per event).
func NewState(clock func() time.Time) *State {
	if clock == nil {
		clock = time.Now
	}
	return &State{max: 4096, clock: clock}
}

// Append records an event as seen (call before processing it so window
// queries include the current event).
func (s *State) Append(ev *bellapi.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	if len(s.events) > s.max {
		s.events = s.events[len(s.events)-s.max:]
	}
}

// SetRule binds the matched rule for the current event (post_route stages).
func (s *State) SetRule(r *rule.Rule) {
	s.mu.Lock()
	s.rule = r
	s.mu.Unlock()
}

// Rule returns the rule matched by the current event (nil pre-route).
func (s *State) Rule() *rule.Rule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rule
}

// Clock returns the pipeline clock (injectable for tests).
func (s *State) Clock() time.Time { return s.clock() }

// RuleState is part of bellapi.PipelineState; the cooldown gate reads its
// anchor straight from the store instead, so this returns zero.
func (s *State) RuleState(int64) bellapi.RuleState { return bellapi.RuleState{} }

// arrival reports when the pipeline received the event: window membership
// follows CreatedAt, never the sender-supplied FiredAt (Alertmanager maps
// startsAt into FiredAt, so a replayed old alarm would otherwise truncate
// the window scan for later normal events — #114). Falls back to FiredAt
// for synthetic events that predate CreatedAt.
func arrival(ev *bellapi.Event) time.Time {
	if !ev.CreatedAt.IsZero() {
		return ev.CreatedAt
	}
	return ev.FiredAt
}

// RecentEvents returns events with the dedup key within the window
// (newest first), including the current event.
func (s *State) RecentEvents(dedupKey string, window time.Duration) []bellapi.EventRef {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []bellapi.EventRef
	for i := len(s.events) - 1; i >= 0; i-- {
		ev := s.events[i]
		if now.Sub(arrival(ev)) > window {
			continue // full-ring scan: timestamps are not guaranteed monotonic
		}
		if ev.DedupKey == dedupKey {
			out = append(out, bellapi.EventRef{ID: ev.ID, DedupKey: ev.DedupKey, Severity: ev.Severity, FiredAt: ev.FiredAt})
		}
	}
	return out
}

// RecentBySourceRef returns recent events of one source_ref, newest first,
// excluding the given event id. Internal gates (dependency suppression,
// similarity aggregation, common cause) use this.
func (s *State) RecentBySourceRef(sourceRef string, window time.Duration, excludeID string) []*bellapi.Event {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*bellapi.Event
	for i := len(s.events) - 1; i >= 0; i-- {
		ev := s.events[i]
		if now.Sub(arrival(ev)) > window {
			continue
		}
		if ev.SourceRef == sourceRef && ev.ID != excludeID {
			out = append(out, ev)
		}
	}
	return out
}
