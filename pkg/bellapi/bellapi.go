// Package bellapi defines MiBeeBell's three stable extension contracts
// (ADR-028): Channel (notification sinks), Processor (pipeline stages — the
// four built-in gates and the L0 algorithms implement it too) and Analyzer
// (AI enrichment entry that can annotate but never gate).
//
// These interfaces live outside internal/ so third-party extensions can import
// them; they are a public compatibility contract — breaking changes require a
// major-version note (see docs/extensibility.md §6).
package bellapi

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Severity levels, ordered.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityError    = "error"
	SeverityCritical = "critical"
)

// SeverityRank returns an ordering for severity strings; unknown values rank 0.
func SeverityRank(s string) int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityError:
		return 3
	case SeverityCritical:
		return 4
	default:
		return 0
	}
}

// NewEventID returns a time-ordered UUID v7 (index-friendly primary key).
func NewEventID() string { return uuid.NewString() }

// Event is the normalized unit flowing through the pipeline.
type Event struct {
	ID          string
	Source      string // mibee-nvr | mibee-steward | prometheus | custom-*
	SourceRef   string // camera/device id — cooldown dimension
	Type        string // health.lost | motion.person | device_lost ...
	Severity    string // one of the Severity constants
	Title       string
	Body        string
	Tags        map[string]string // camera_name, zone, network, depends_on ...
	DedupKey    string            // default AutoDedupKey; Alertmanager uses groupKey
	DedupCount  int               // merged occurrence count (dedup window)
	SnapshotURL string
	Node        string // handling node (mesh, ADR-029); single-node = hostname
	Lang        string // optional per-sender notification language (envelope `lang`); empty = global default
	FiredAt     time.Time
	ResolvedAt  *time.Time // non-nil marks a resolve event
	RawJSON     string     // original payload for audit/replay
	CreatedAt   time.Time
}

// IsResolved reports whether the event resolves a previous alert.
func (e *Event) IsResolved() bool { return e.ResolvedAt != nil }

// AutoDedupKey builds the default dedup key for source/type/ref triples.
func AutoDedupKey(source, eventType, sourceRef string) string {
	return source + "/" + eventType + "/" + sourceRef
}

// Stage positions a Processor on the pipeline chain.
type Stage int

// Pipeline stages, in execution order.
const (
	StagePreRoute    Stage = iota // normalize, persist filter, EWMA tagging
	StagePostRoute                // silence, dedup, cooldown
	StagePreDispatch              // common-cause merge, dependency suppress, enrich (Analyzer)
)

func (s Stage) String() string {
	switch s {
	case StagePreRoute:
		return "pre_route"
	case StagePostRoute:
		return "post_route"
	case StagePreDispatch:
		return "pre_dispatch"
	default:
		return "unknown"
	}
}

// Decision is a Processor's verdict for one event.
type Decision struct {
	Drop     bool   // record but do not notify (silenced/suppressed)
	Notify   bool   // fast-path release (used by resolved events)
	Modified bool   // ev was changed in place
	Reason   string // audit reason
}

// RenderedMessage is the already-rendered payload a Channel sends.
type RenderedMessage struct {
	Title       string
	Body        string
	Markdown    bool
	Severity    string // the alert's severity — kept on recoveries too (what recovered)
	SnapshotURL string
	Lang        string
	EventID     string
	DedupKey    string // pairs a fault with its recovery (incident channels resolve by it)
	// Resolved marks a recovery: channels must not deliver it as a fresh
	// fault (no urgent priority, incident channels resolve/close by
	// DedupKey instead of triggering).
	Resolved bool
	// Routing context for channels that re-dispatch the event elsewhere
	// (the federation forward channel runs its selector on these). Zero
	// values for channels that never look — additive, non-breaking.
	Source    string
	SourceRef string
	Type      string
	Tags      map[string]string
	// DeepLink is an optional client-side destination carried to push
	// channels (the ecosystem client). Bell carries it opaquely: the scheme/host/path
	// table belongs to the App (#5 open point 2). Empty = field absent.
	DeepLink string
}

// Channel is a notification sink plugin (dispatch owns retry/rate/audit).
type Channel interface {
	Name() string
	Send(ctx context.Context, msg RenderedMessage) error
	RateLimit() (burst int, window time.Duration)
}

// EventRef is a lightweight historical event reference for window queries.
type EventRef struct {
	ID       string
	DedupKey string
	Severity string
	FiredAt  time.Time
}

// RuleState exposes per-rule cooldown state to Processors (read-only).
type RuleState struct {
	LastTriggeredAt time.Time
}

// PipelineState gives Processors read-only access to window queries.
type PipelineState interface {
	RecentEvents(dedupKey string, window time.Duration) []EventRef
	RuleState(ruleID int64) RuleState
}

// Processor is a pipeline stage plugin; the four gates and L0 algorithms
// implement it themselves — new algorithms plug in the same way (ADR-028).
// Implementations must not share mutable state; all coordination goes through
// PipelineState so any chain order stays predictable and unit-testable.
type Processor interface {
	Name() string
	Stage() Stage
	Process(ctx context.Context, ev *Event, st PipelineState) (Decision, error)
}

// Enrichment is Analyzer output: annotation only, never a gate (ADR-009).
type Enrichment struct {
	Summary      string            `json:"summary"`       // human summary preferred over template text
	SeverityHint string            `json:"severity_hint"` // may only downgrade, never escalate
	Tags         map[string]string `json:"tags"`          // semantic labels
	ClusterHint  string            `json:"cluster_hint"`  // clustering suggestion for dedup enhancement
}

// Analyzer is the AI middle entry (tier 1 = local model, 2 = cloud LLM).
type Analyzer interface {
	Name() string
	Tier() int
	Analyze(ctx context.Context, ev *Event) (Enrichment, error)
}
