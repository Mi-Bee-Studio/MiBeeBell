// Package subscription is the per-person layer of the notification stream
// (P2, owner-adopted design docs/p2-design.md §1, plan B): after every gate
// has passed and a notification exists, it fans out to each matching
// subscription — rules decide WHETHER an event alerts, subscriptions decide
// WHO hears it, WHERE and WHEN. Gates are not re-run per person: the
// dedup/cooldown/silence verdict is the notification's, a subscription only
// picks its audience.
//
// Quiet hours (owner ruling 2026-11-09): inside a subscriber's daily window
// critical breaks through (unless turned off), error is held and arrives in
// the summary sent when the window ends — never dropped — and warning/info
// are held for that summary too, or dropped when the subscriber chose so.
package subscription

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ParseQuietHours parses a daily "HH:MM-HH:MM" window into minutes of day.
// start == end is an empty window (never quiet); start > end wraps midnight.
func ParseQuietHours(s string) (start, end int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("quiet hours %q: want HH:MM-HH:MM", s)
	}
	if start, err = parseHM(a); err != nil {
		return 0, 0, fmt.Errorf("quiet hours %q: %w", s, err)
	}
	if end, err = parseHM(b); err != nil {
		return 0, 0, fmt.Errorf("quiet hours %q: %w", s, err)
	}
	return start, end, nil
}

func parseHM(s string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, fmt.Errorf("bad time %q", s)
	}
	hh, err1 := strconv.Atoi(strings.TrimSpace(h))
	mm, err2 := strconv.Atoi(strings.TrimSpace(m))
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || len(strings.TrimSpace(m)) != 2 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	return hh*60 + mm, nil
}

// InQuietHours reports whether now (already in the subscriber's timezone)
// falls inside the window. An empty or unparsable window is never quiet: a
// broken setting must not swallow anyone's alerts.
func InQuietHours(window string, now time.Time) bool {
	if strings.TrimSpace(window) == "" {
		return false
	}
	start, end, err := ParseQuietHours(window)
	if err != nil {
		return false
	}
	m := now.Hour()*60 + now.Minute()
	if start <= end {
		return m >= start && m < end
	}
	return m >= start || m < end
}

// Decide is one subscription's verdict on one notification: "" (not for
// this subscriber), delivered, held (quiet-hours summary) or dropped (quiet
// hours, low severity, summary off). now is in the subscriber's timezone.
//
// A recovery reaches the subscriber when they asked for recoveries and
// either the recovery itself or the alarm it closes matches — whoever was
// told about the alarm hears the all-clear, even if the sender trimmed the
// recovery's tags. firing looks that alarm up lazily (nil = none on
// record). Inside quiet hours a recovery travels with the urgency of the
// alarm it closes: the all-clear of a critical that woke someone wakes
// them too.
func Decide(s store.Subscription, n *store.Notification, ev *bellapi.Event, now time.Time,
	firing func() *bellapi.Event) string {
	if !s.Enabled || n == nil || ev == nil {
		return ""
	}
	sev := n.Severity
	if n.Resolved {
		if !s.NotifyResolved {
			return ""
		}
		alarm := firing()
		if !s.Match.Matches(ev) && (alarm == nil || !s.Match.Matches(alarm)) {
			return ""
		}
		if alarm != nil && bellapi.SeverityRank(alarm.Severity) > bellapi.SeverityRank(sev) {
			sev = alarm.Severity
		}
	} else if !s.Match.Matches(ev) {
		return ""
	}
	if !InQuietHours(s.QuietHours, now) {
		return store.RecipientDelivered
	}
	switch rank := bellapi.SeverityRank(sev); {
	case sev == bellapi.SeverityCritical && s.CriticalBypass:
		return store.RecipientDelivered
	case rank >= bellapi.SeverityRank(bellapi.SeverityError):
		return store.RecipientHeld // delayed to the window's end, never dropped
	case s.QuietDigest:
		return store.RecipientHeld
	default:
		return store.RecipientDropped
	}
}
