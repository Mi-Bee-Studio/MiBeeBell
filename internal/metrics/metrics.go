// Package metrics registers the Prometheus collectors (docs/architecture
// §8). Handlers and main increment; /metrics is served by Handler().
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	// EventsIngested counts events accepted into the bus, by source.
	EventsIngested = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_events_ingested_total", Help: "Events normalized and accepted into the bus, by source.",
	}, []string{"source"})

	// EventsDropped counts events dropped before dispatch, by stage.
	EventsDropped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_events_dropped_total", Help: "Events dropped before dispatch, by stage (gate reason class).",
	}, []string{"stage"})

	// NotificationsTotal counts created notifications, by severity.
	NotificationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_notifications_total", Help: "Notifications created, by severity.",
	}, []string{"severity"})

	// CooldownDeferrals counts firings that re-opened an alert inside a
	// cooldown window, by outcome: deferred (held until the window end),
	// delivered, cancelled (a resolve came first) or discarded (silenced,
	// no matching rule any more, or dropped by a later stage at delivery).
	CooldownDeferrals = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_cooldown_deferrals_total", Help: "Re-opened alerts held by a cooldown window, by outcome (deferred|delivered|cancelled|discarded).",
	}, []string{"outcome"})

	// Deliveries counts delivery attempts, by channel and status.
	Deliveries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_deliveries_total", Help: "Delivery attempts, by channel and status.",
	}, []string{"channel", "status"})
	// Enrich counts external enricher calls by instance and result (applied|noop|error).
	Enrich = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_enrich_total", Help: "External http_enrich calls, by instance and result (applied|noop|error).",
	}, []string{"name", "result"})

	// IngestRejected counts webhook ingest denials by reason — the leak/
	// abuse discovery signal for token security (ADR-034 hardening).
	IngestRejected = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_ingest_rejected_total", Help: "Webhook ingest requests rejected, by reason (unknown_token|rate_limited).",
	}, []string{"reason"})

	// AICalls counts analyzer invocations by analyzer and result.
	AICalls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_ai_calls_total", Help: "Analyzer calls, by analyzer and result (ok|error|timeout|panic|cache_hit|budget_skipped|breaker_skipped).",
	}, []string{"analyzer", "result"})

	// AIBreakerOpens counts per-analyzer breaker open transitions (ADR-032):
	// increase() = the analyzer went from failing-fast-eligible to dead.
	AIBreakerOpens = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_ai_breaker_opens_total", Help: "AI analyzer breaker open transitions (consecutive failures tripped).",
	}, []string{"analyzer"})

	// AIBreakerState is 1 for the analyzer's CURRENT breaker state, 0 for the
	// others (closed|open|half_open) — dashboard-friendly.
	AIBreakerState = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "bell_ai_breaker_state", Help: "AI analyzer breaker state (1 = current of closed|open|half_open).",
	}, []string{"analyzer", "state"})

	// AIRewrite counts notification-text rewrites (ok) and degradation
	// (error — the original template text was sent instead).
	AIRewrite = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_ai_rewrite_total", Help: "AI notification-text rewrites, by result (ok|error).",
	}, []string{"result"})
)

// RegisterGaugeFunc adds a live gauge (bus backlog, pending escalations...).
func RegisterGaugeFunc(name, help string, fn func() float64) {
	prometheus.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: name, Help: help,
	}, fn))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.Handler() }

// Heartbeat watchdog (migration 005): one counter per raised outage and a
// live gauge of seconds since each monitored source's last beat — "is the
// alerting center itself healthy" at a glance.
var (
	HeartbeatTimeouts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_heartbeat_timeouts_total", Help: "Dead man's switch outages raised (one per outage, by source).",
	}, []string{"source"})

	HeartbeatLastBeat = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "bell_heartbeat_last_beat_seconds", Help: "Seconds since the monitored source's last heartbeat (0 = never beat).",
	}, []string{"source"})
)

// ChannelChecks counts scheduled channel health probes by outcome (P0-2).
var ChannelChecks = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_channel_checks_total", Help: "Scheduled channel health probes, by channel and outcome (ok|fail).",
}, []string{"channel", "result"})

// DigestSent counts daily-digest deliveries per channel and outcome (P0-3).
var DigestSent = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_digest_sent_total", Help: "Daily digest deliveries, by channel and result (ok|fail).",
}, []string{"channel", "result"})

// SubscriptionFanout counts per-subscription fan-out decisions (P2
// subscription layer): delivered now, held for the quiet-hours summary,
// or dropped during quiet hours.
var SubscriptionFanout = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_subscription_fanout_total", Help: "Subscription fan-out decisions, by outcome (delivered|held|dropped).",
}, []string{"outcome"})

// QuietSummaries counts quiet-hours summaries, by result: sent, failed
// (retried next sweep), peer (a mesh peer sent it), discarded (the
// subscription is gone/disabled or the summary aged out undeliverable).
var QuietSummaries = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_subscription_quiet_summaries_total", Help: "Quiet-hours summaries, by result (sent|failed|peer|discarded).",
}, []string{"result"})

// IngestProtocols counts accepted /hook requests by detected protocol
// (Grafana ingress-protocol panel, #125).
var IngestProtocols = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_ingest_protocol_total",
	Help: "Accepted universal-hook requests by detected protocol.",
}, []string{"protocol"})

// FederationPushes counts cross-site silence pushes by site and result
// (Grafana cross-site panel, #125).
var FederationPushes = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "bell_federation_push_total",
	Help: "Federation M1 silence pushes by site and result (ok|error).",
}, []string{"site", "result"})

// HeartbeatState exposes the heartbeat state machine phase per source
// (#128): unknown | healthy | late | down (one-hot gauges).
var HeartbeatState = promauto.NewGaugeVec(prometheus.GaugeOpts{
	Name: "bell_heartbeat_state",
	Help: "Current dead-man switch phase per source (unknown|healthy|late|down).",
}, []string{"source", "state"})

