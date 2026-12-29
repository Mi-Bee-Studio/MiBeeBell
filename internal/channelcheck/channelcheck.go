// Package channelcheck implements the periodic channel health probe
// (P0-2): delivery-driven health only learns from real traffic, so a
// credential that expires during a quiet night stays invisible until the
// next alert fails. The checker probes every enabled channel on a fixed
// cadence and records ok/degraded through the same health_status column
// the delivery path maintains.
//
// State flips raise self-alerts through the normal pipeline (same shape
// as the AI analyzer self-alerts): source "mibee-bell", type
// channel.unhealthy, dedup key channel-unhealthy-<name> — the recovery
// beat pairs via ResolvedAt. First-probe failures DO alert: a channel's
// existence is its baseline (unlike heartbeat sources, channels are
// explicitly built and already have a manual test button).
package channelcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(ev *bellapi.Event)
}

// probeMessage is distinguishable from a manual channel test so group
// members can tell scheduled checks from button clicks.
func probeMessage(name string) bellapi.RenderedMessage {
	return bellapi.RenderedMessage{
		Title:    "🩺【信息】MiBeeBell 渠道自动巡检",
		Body:     fmt.Sprintf("scheduled health probe · channel %s\n— MiBeeBell · channelcheck", name),
		Severity: bellapi.SeverityInfo,
		Lang:     "zh-CN",
	}
}

// Probe builds one channel from its stored row and sends a probe message.
// Returns ok + the error text (empty when ok) + send latency.
func Probe(ctx context.Context, row store.Channel) (ok bool, errMsg string, took time.Duration) {
	var cfg map[string]string
	_ = json.Unmarshal([]byte(row.ConfigJSON), &cfg)
	ch, err := channel.Build(row.Type, cfg)
	if err != nil {
		return false, "build: " + err.Error(), 0
	}
	start := time.Now()
	perr := ch.Send(ctx, probeMessage(row.Name))
	took = time.Since(start).Round(time.Millisecond)
	if perr != nil {
		return false, perr.Error(), took
	}
	return true, "", took
}

// unhealthyEvent / recoveredEvent build the paired self-alerts.
func unhealthyEvent(row store.Channel, errMsg string, now time.Time, node string) *bellapi.Event {
	return &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-bell", Type: "channel.unhealthy",
		Severity: bellapi.SeverityError,
		Title:    fmt.Sprintf("渠道 %s 巡检失败", row.Name),
		Body:     fmt.Sprintf("自动巡检发送测试消息失败：%s。投递到该渠道的告警可能丢失，请到「通知渠道」页检查配置。", errMsg),
		Tags:     map[string]string{"channel": row.Name, "channel_type": row.Type},
		DedupKey: "channel-unhealthy-" + row.Name,
		Node:     node, FiredAt: now, CreatedAt: now,
	}
}

func recoveredEvent(row store.Channel, now time.Time, node string) *bellapi.Event {
	return &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-bell", Type: "channel.unhealthy",
		Severity: bellapi.SeverityInfo,
		Title:    fmt.Sprintf("渠道 %s 巡检恢复", row.Name),
		Body:     "自动巡检发送测试消息成功，渠道已恢复可用。",
		Tags:     map[string]string{"channel": row.Name, "channel_type": row.Type},
		DedupKey: "channel-unhealthy-" + row.Name,
		Node:     node, FiredAt: now, CreatedAt: now,
		ResolvedAt: &now,
	}
}

// Runner is the periodic checker loop.
type Runner struct {
	db      *store.DB
	bus     Publisher
	node    string
	log     *slog.Logger
	timeout time.Duration
	clock   func() time.Time
}

// NewRunner wires the probe loop (timeout bounds each channel send).
func NewRunner(db *store.DB, bus Publisher, node string, log *slog.Logger, timeout time.Duration) *Runner {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Runner{db: db, bus: bus, node: node, log: log, timeout: timeout, clock: time.Now}
}

// SetTimeout updates the per-probe timeout hot (settings save).
func (r *Runner) SetTimeout(timeout time.Duration) {
	if timeout > 0 {
		r.timeout = timeout
	}
}

// WithClock injects a deterministic clock (tests).
func (r *Runner) WithClock(fn func() time.Time) *Runner { r.clock = fn; return r }

// Run blocks until ctx is done, probing every enabled channel each tick.
func (r *Runner) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.CheckOnce(ctx); err != nil {
				r.log.Warn("channel check sweep failed", "err", err)
			}
		}
	}
}

// CheckOnce probes every enabled channel once (exported for tests).
func (r *Runner) CheckOnce(ctx context.Context) error {
	rows, err := r.db.ListChannels(ctx)
	if err != nil {
		return err
	}
	now := r.clock()
	for _, row := range rows {
		if !row.Enabled || row.EffectiveMode() == store.ChannelModeTemplate {
			continue // template channels have no recipient of their own to probe
		}
		was := row.HealthStatus // pre-probe state for flip detection
		pctx, cancel := context.WithTimeout(ctx, r.timeout)
		ok, errMsg, took := Probe(pctx, row)
		cancel()

		status := "ok"
		if !ok {
			status = "degraded"
		}
		if err := r.db.UpdateChannelHealth(ctx, row.Name, status); err != nil {
			r.log.Warn("channel check persist failed", "channel", row.Name, "err", err)
		}
		metrics.ChannelChecks.WithLabelValues(row.Name, boolLabel(ok)).Inc()

		switch {
		case !ok && was != "degraded":
			r.bus.Publish(unhealthyEvent(row, errMsg, now, r.node))
			r.log.Warn("channel check failed", "channel", row.Name, "err", errMsg, "took", took.String())
		case ok && was == "degraded":
			r.bus.Publish(recoveredEvent(row, now, r.node))
			r.log.Info("channel check recovered", "channel", row.Name, "took", took.String())
		}
	}
	return nil
}

func boolLabel(ok bool) string {
	if ok {
		return "ok"
	}
	return "fail"
}
