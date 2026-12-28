package pipeline

import (
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Outcome is one recent pipeline verdict (in-memory ring, newest first):
// enough for setup self-test diagnosis and operational UI without a schema
// migration. Outcome ∈ notified | dropped | degraded; Gate/Reason name the
// stage that accepted or rejected the event (#108).
type Outcome struct {
	EventID        string    `json:"event_id"`
	Source         string    `json:"source"`
	SourceRef      string    `json:"source_ref"`
	Type           string    `json:"type"`
	Title          string    `json:"title"`
	At             time.Time `json:"at"`
	Outcome        string    `json:"outcome"`
	Gate           string    `json:"gate,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Rule           string    `json:"rule,omitempty"`
	NotificationID string    `json:"notification_id,omitempty"`
}

const outcomeRingMax = 128

func (r *Runner) recordOutcome(ev *bellapi.Event, o Outcome) {
	if ev != nil {
		o.EventID, o.Source, o.SourceRef, o.Type, o.Title = ev.ID, ev.Source, ev.SourceRef, ev.Type, ev.Title
	}
	if o.At.IsZero() {
		o.At = r.clock()
	}
	r.outcomeMu.Lock()
	r.outcomes = append(r.outcomes, o)
	if len(r.outcomes) > outcomeRingMax {
		r.outcomes = r.outcomes[len(r.outcomes)-outcomeRingMax:]
	}
	hook := r.outcomeHook
	r.outcomeMu.Unlock()
	if hook != nil {
		hook(o)
	}
}

// RecentOutcomes returns the newest-first copy of the pipeline outcome ring.
func (r *Runner) RecentOutcomes() []Outcome {
	r.outcomeMu.Lock()
	defer r.outcomeMu.Unlock()
	out := make([]Outcome, len(r.outcomes))
	for i := range r.outcomes {
		out[len(r.outcomes)-1-i] = r.outcomes[i]
	}
	return out
}
