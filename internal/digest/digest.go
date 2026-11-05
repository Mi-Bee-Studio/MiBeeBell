// Package digest implements the scheduled daily summary (P0-3): at the
// configured local hour it aggregates the previous day's notifications
// (severity counts + top sources + the notable titles) and delivers the
// digest straight to the configured channels — a digest is a report, not
// an alert, so it bypasses the pipeline (no rules/silences/dedup) exactly
// like the channel health probe.
//
// Delivery-once semantics survive restarts via a one-row state table
// (migration 006): the runner fires only when now crosses the configured
// hour and no digest was recorded for that day.
package digest

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Config is the digest shape shared by config parsing and the runner.
type Config struct {
	Enabled  bool
	Hour     int      // 0..23, local time (render.timezone)
	Channels []string // delivery targets (channel names)
	MinCount int      // skip when the day had fewer notifications
}

// DayWindow returns the [from, to) unix-ms window of the FULL DAY BEFORE
// now, in the given location (nil = UTC).
func DayWindow(now time.Time, loc *time.Location) (fromMS, toMS int64) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	y, m, d := local.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	return todayStart.AddDate(0, 0, -1).UnixMilli(), todayStart.UnixMilli()
}

// ShouldSend reports whether the daily digest for now's date is due: the
// configured hour has been reached and no digest was recorded for that
// day (lastSentDay is "2006-01-02" in the digest location).
func ShouldSend(cfg Config, now time.Time, loc *time.Location, lastSentDay string) bool {
	if !cfg.Enabled || len(cfg.Channels) == 0 {
		return false
	}
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	if local.Hour() < cfg.Hour {
		return false
	}
	return local.Format("2006-01-02") != lastSentDay
}

// Build renders the digest message from the window's notifications.
// Returns nil when the digest should be skipped (below MinCount).
func Build(cfg Config, rows []store.Notification, day time.Time, loc *time.Location) *bellapi.RenderedMessage {
	if loc == nil {
		loc = time.UTC
	}
	min := cfg.MinCount
	if min < 1 {
		min = 1
	}
	if len(rows) < min {
		return nil
	}
	sevCount := map[string]int{}
	srcCount := map[string]int{}
	for _, n := range rows {
		sevCount[n.Severity]++
		if n.Source != "" {
			srcCount[n.Source]++
		}
	}
	critical := sevCount["error"] + sevCount["critical"]

	title := fmt.Sprintf("MiBeeBell 日报 %s：%d 条告警", day.In(loc).Format("01-02"), len(rows))
	if critical > 0 {
		title += fmt.Sprintf("（%d 严重）", critical)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "昨日（%s）共 %d 条通知。", day.In(loc).Format("2006-01-02"), len(rows))
	var sevs []string
	for _, s := range []string{"critical", "error", "warning", "info"} {
		if sevCount[s] > 0 {
			sevs = append(sevs, fmt.Sprintf("%s %d", s, sevCount[s]))
		}
	}
	if len(sevs) > 0 {
		fmt.Fprintf(&b, " 严重度：%s。", strings.Join(sevs, " / "))
	}
	type kv struct {
		k string
		v int
	}
	var srcs []kv
	for k, v := range srcCount {
		srcs = append(srcs, kv{k, v})
	}
	sort.Slice(srcs, func(i, j int) bool {
		if srcs[i].v == srcs[j].v {
			return srcs[i].k < srcs[j].k
		}
		return srcs[i].v > srcs[j].v
	})
	if len(srcs) > 3 {
		srcs = srcs[:3]
	}
	if len(srcs) > 0 {
		parts := make([]string, len(srcs))
		for i, s := range srcs {
			parts[i] = fmt.Sprintf("%s %d", s.k, s.v)
		}
		fmt.Fprintf(&b, " 主要来源：%s。", strings.Join(parts, " / "))
	}
	// notable titles: error+critical, newest first (store order), ≤10
	var notable []string
	for _, n := range rows {
		if n.Severity == "error" || n.Severity == "critical" {
			note := fmt.Sprintf("· %s %s", n.CreatedAt.In(loc).Format("15:04"), n.Title)
			if n.Source != "" {
				note += "（" + n.Source + "）"
			}
			notable = append(notable, note)
			if len(notable) >= 10 {
				break
			}
		}
	}
	if len(notable) > 0 {
		b.WriteString("\n严重条目：\n")
		b.WriteString(strings.Join(notable, "\n"))
	} else {
		b.WriteString("\n无严重条目，安心的一天。")
	}

	return &bellapi.RenderedMessage{
		Title:    title,
		Body:     b.String(),
		Severity: bellapi.SeverityInfo,
		Lang:     "zh-CN",
	}
}

// Send delivers the rendered digest to each named channel directly
// (missing/disabled channels are skipped — the digest must not die
// because one target was renamed). Returns the number of channels it
// reached.
func Send(ctx context.Context, rows []store.Channel, names []string, msg bellapi.RenderedMessage) (sent int) {
	byName := map[string]store.Channel{}
	for _, c := range rows {
		byName[c.Name] = c
	}
	for _, name := range names {
		c, ok := byName[name]
		if !ok || !c.Enabled {
			continue
		}
		var cfg map[string]string
		_ = json.Unmarshal([]byte(c.ConfigJSON), &cfg)
		ch, err := channel.Build(c.Type, cfg)
		if err != nil {
			metrics.DigestSent.WithLabelValues(name, "fail").Inc()
			continue
		}
		if err := ch.Send(ctx, msg); err != nil {
			metrics.DigestSent.WithLabelValues(name, "fail").Inc()
			continue
		}
		metrics.DigestSent.WithLabelValues(name, "ok").Inc()
		sent++
	}
	return sent
}
