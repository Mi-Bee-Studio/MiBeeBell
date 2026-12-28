// Package heartbeat implements the dead man's switch (migration 005):
// monitored ingest tokens must POST /api/ingest/heartbeat/{token} within
// their configured timeout, or this watchdog raises one heartbeat.timeout
// event through the normal pipeline — rules, silences, cooldowns and
// channels apply as usual. A later beat publishes the paired resolved
// event (same dedup key), so NotifyResolved rules complete the pair.
//
// Design notes:
//   - "never beat" (no baseline) never alerts — a freshly configured
//     source isn't down, it just isn't wired up yet;
//   - severity is error on purpose: the sustained-N persist_filter gate
//     drops isolated info/warning events, and a heartbeat timeout must
//     survive it (the same reasoning as the setup wizard's test event);
//   - the alerted state is persisted, so exactly one timeout event fires
//     per outage (no flap storm on every scan tick).
package heartbeat

import (
	"fmt"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// DedupKey is the pairing key shared by the timeout and resolved events
// (fault ↔ recovery must use the same key, docs/api.md §1).
func DedupKey(source string) string {
	return source + "/heartbeat.timeout"
}

// ShouldAlert reports whether a watch has crossed its timeout while still
// in the ok state (one event per outage — the state machine gates the rest).
func ShouldAlert(w store.HeartbeatWatch, nowMS int64) bool {
	if (w.State != store.HeartbeatOK && w.State != store.HeartbeatLate) || w.LastBeatMS == 0 {
		return false // already alerted, or no baseline yet
	}
	return Evaluate(w, time.UnixMilli(nowMS)).Phase == "down"
}

// TimeoutEvent builds the outage event. The source is the token's bound
// default_source so the event flows through that team's rules.
func TimeoutEvent(w store.HeartbeatWatch, now time.Time, node string) *bellapi.Event {
	last := time.UnixMilli(w.LastBeatMS)
	over := now.Sub(last).Round(time.Second)
	st := Evaluate(w, now)
	schedule := w.Schedule
	if schedule == "" {
		schedule = fmt.Sprintf("interval:%ds", w.TimeoutS)
	}
	tags := map[string]string{
		"heartbeat":  "1",
		"token_name": w.Name,
		"schedule":   schedule,
	}
	if w.Timezone != "" {
		tags["timezone"] = w.Timezone
	}
	if w.GraceS > 0 {
		tags["grace_s"] = fmt.Sprintf("%d", w.GraceS)
	}
	return &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    w.Source,
		SourceRef: w.SourceRef,
		Type:      "heartbeat.timeout",
		Severity:  bellapi.SeverityError,
		Title:     fmt.Sprintf("%s 心跳超时（%s 未收到心跳）", sourceLabel(w), over),
		Body: fmt.Sprintf("最后心跳 %s（计划 %s，宽限 %ds，判定截止 %s）。源恢复心跳后会自动发送 resolved 通知。",
			last.Format("2006-01-02 15:04:05"), schedule, w.GraceS, st.Deadline.Format("2006-01-02 15:04:05")),
		Tags:      tags,
		DedupKey:  DedupKey(w.Source),
		Node:      node,
		FiredAt:   now,
		CreatedAt: now,
	}
}

// ResolvedEvent builds the recovery half of the pair (same dedup key).
func ResolvedEvent(w store.HeartbeatWatch, now time.Time, node string) *bellapi.Event {
	ev := TimeoutEvent(w, now, node)
	ev.ID = bellapi.NewEventID()
	ev.Title = fmt.Sprintf("%s 心跳恢复", sourceLabel(w))
	ev.Body = fmt.Sprintf("源已恢复心跳（此前计划 %s，宽限 %ds）。", w.Schedule, w.GraceS)
	resolved := now
	ev.ResolvedAt = &resolved
	ev.CreatedAt = now
	return ev
}

// sourceLabel prefers the human token name, falling back to the source.
func sourceLabel(w store.HeartbeatWatch) string {
	if w.Name != "" {
		return w.Name
	}
	return w.Source
}
