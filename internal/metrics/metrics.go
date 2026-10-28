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

	// Deliveries counts delivery attempts, by channel and status.
	Deliveries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_deliveries_total", Help: "Delivery attempts, by channel and status.",
	}, []string{"channel", "status"})
	// Enrich counts external enricher calls by instance and result (applied|noop|error).
	Enrich = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_enrich_total", Help: "External http_enrich calls, by instance and result (applied|noop|error).",
	}, []string{"name", "result"})

	// AICalls counts analyzer invocations by analyzer and result.
	AICalls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "bell_ai_calls_total", Help: "Analyzer calls, by analyzer and result (ok|error|cache_hit|budget_skipped).",
	}, []string{"analyzer", "result"})
)

// RegisterGaugeFunc adds a live gauge (bus backlog, pending escalations...).
func RegisterGaugeFunc(name, help string, fn func() float64) {
	prometheus.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: name, Help: help,
	}, fn))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.Handler() }
