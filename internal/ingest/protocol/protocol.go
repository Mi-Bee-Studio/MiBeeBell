// Package protocol defines the canonical protocol keys of the universal
// /hook/{token} ingest entry and the per-token protocol sets (migration
// 014). Every layer that names a protocol — the seed, the management API,
// the hook detector, the registry — speaks these exact strings.
package protocol

import "slices"

// The nine payload shapes the hook entry can recognize and decode. webhook
// is the MiBee internal Bell envelope and comes first in the detection
// cascade so internal senders are never misclassified.
const (
	Webhook      = "webhook"      // MiBee internal Bell envelope (docs/api.md §1)
	Alertmanager = "alertmanager" // Prometheus Alertmanager webhook v4
	Grafana      = "grafana"      // Grafana unified alerting / legacy panel webhook
	PagerDuty    = "pagerduty"    // PagerDuty Events API v2 enqueue
	Simple       = "simple"       // ntfy / Gotify simple JSON
	Bark         = "bark"         // Bark path form / device_key JSON
	Feishu       = "feishu"       // Feishu custom robot
	WeCom        = "wecom"        // WeCom group robot
	DingTalk     = "dingtalk"     // DingTalk custom robot
)

// All is the full protocol set in cascade order (also the migration 014
// backfill list).
var All = []string{Webhook, Alertmanager, Grafana, PagerDuty, Simple, Bark, Feishu, WeCom, DingTalk}

// Valid reports whether key is a known protocol key.
func Valid(key string) bool {
	return slices.Contains(All, key)
}

// Dedup validates, de-duplicates and canonicalizes a caller-supplied
// protocol set, preserving the caller's order. Unknown keys are dropped.
func Dedup(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if !Valid(k) || slices.Contains(out, k) {
			continue
		}
		out = append(out, k)
	}
	return out
}
