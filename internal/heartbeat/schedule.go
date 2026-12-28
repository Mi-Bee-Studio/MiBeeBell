package heartbeat

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// Schedule is a parsed heartbeat cadence (#128): either an interval
// (optionally legacy timeout_s) or a calendar spec (5-field cron or systemd
// OnCalendar). Evaluation is pure so the state machine is unit-testable
// under timezone switches and DST boundaries.
type Schedule struct {
	Kind     string // interval | cron | oncalendar
	Interval time.Duration
	Loc      *time.Location
	cron     *cronSpec
	oncal    *oncalSpec
}

// ParseSchedule parses the token's heartbeat_schedule + heartbeat_timezone.
// Empty schedule/timeout fall back to the legacy interval (timeoutS).
// Accepted forms:
//
//	""                 → legacy interval using timeoutS (0 = disabled)
//	"interval:30m"     → Go duration or "<n>s"/"<n>m"/"<n>h"
//	"cron:0 9 * * *"   → 5-field cron (also bare "0 9 * * *")
//	"oncalendar:*-*-* 09:00:00" / "OnCalendar=..." / bare "*-*-* 09:00"
//	"daily" / "hourly" / "weekly"
func ParseSchedule(spec, tz string, timeoutS int) (*Schedule, error) {
	loc := time.Local
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, fmt.Errorf("heartbeat timezone %q: %w", tz, err)
		}
		loc = l
	}
	s := strings.TrimSpace(spec)
	lower := strings.ToLower(s)
	switch lower {
	case "":
		if timeoutS <= 0 {
			return nil, nil
		}
		return &Schedule{Kind: "interval", Interval: time.Duration(timeoutS) * time.Second, Loc: loc}, nil
	case "hourly":
		return &Schedule{Kind: "oncalendar", Loc: loc, oncal: &oncalSpec{hours: nil, minute: 0, allHours: true}}, nil
	case "daily":
		return &Schedule{Kind: "oncalendar", Loc: loc, oncal: &oncalSpec{hours: []int{0}, minute: 0}}, nil
	case "weekly":
		return &Schedule{Kind: "oncalendar", Loc: loc, oncal: &oncalSpec{weekdays: map[int]bool{int(time.Monday): true}, hours: []int{0}, minute: 0}}, nil
	}
	if strings.HasPrefix(lower, "interval:") {
		d, err := parseInterval(strings.TrimSpace(s[len("interval:"):]))
		if err != nil {
			return nil, err
		}
		return &Schedule{Kind: "interval", Interval: d, Loc: loc}, nil
	}
	if strings.HasPrefix(lower, "cron:") || len(strings.Fields(s)) == 5 {
		expr := s
		if strings.HasPrefix(lower, "cron:") {
			expr = s[len("cron:"):]
		}
		c, err := parseCron(expr, loc)
		if err != nil {
			return nil, err
		}
		return &Schedule{Kind: "cron", Loc: loc, cron: c}, nil
	}
	if strings.HasPrefix(lower, "oncalendar:") || strings.HasPrefix(lower, "oncalendar=") {
		expr := s[strings.IndexAny(s, ":= ")+1:]
		oc, err := parseOnCalendar(expr)
		if err != nil {
			return nil, err
		}
		return &Schedule{Kind: "oncalendar", Loc: loc, oncal: oc}, nil
	}
	if strings.Contains(s, ":") && strings.Contains(s, " ") {
		oc, err := parseOnCalendar(s)
		if err != nil {
			return nil, err
		}
		return &Schedule{Kind: "oncalendar", Loc: loc, oncal: oc}, nil
	}
	return nil, fmt.Errorf("heartbeat_schedule %q: expected interval:<dur>, cron:<5-field>, oncalendar:<spec>, daily|hourly|weekly", spec)
}

func parseInterval(s string) (time.Duration, error) {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, nil
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("interval %q: expected positive Go duration or seconds", s)
}

// Next returns the first scheduled instant strictly after t (in schedule tz).
func (s *Schedule) Next(t time.Time) time.Time {
	if s == nil {
		return time.Time{}
	}
	t = t.In(s.Loc)
	switch s.Kind {
	case "interval":
		return t.Add(s.Interval)
	case "cron":
		return s.cron.next(t)
	case "oncalendar":
		return s.oncal.next(t)
	}
	return time.Time{}
}

// ── cron (5-field subset: *, a, a-b, */n, lists; names for month/dow) ───

type cronSpec struct {
	min, hour, dom, month, dow   [64]bool
	domRestricted, dowRestricted bool
	loc                          *time.Location
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dowNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

func parseCron(expr string, loc *time.Location) (*cronSpec, error) {
	f := strings.Fields(strings.TrimSpace(expr))
	if len(f) != 5 {
		return nil, fmt.Errorf("cron %q: expected 5 fields", expr)
	}
	c := &cronSpec{loc: loc}
	var err error
	if c.min, err = parseCronField(f[0], 0, 59, nil); err != nil {
		return nil, fmt.Errorf("cron minute: %w", err)
	}
	if c.hour, err = parseCronField(f[1], 0, 23, nil); err != nil {
		return nil, fmt.Errorf("cron hour: %w", err)
	}
	if c.dom, err = parseCronField(f[2], 1, 31, nil); err != nil {
		return nil, fmt.Errorf("cron day-of-month: %w", err)
	}
	if c.month, err = parseCronField(f[3], 1, 12, monthNames); err != nil {
		return nil, fmt.Errorf("cron month: %w", err)
	}
	if c.dow, err = parseCronField(f[4], 0, 6, dowNames); err != nil {
		return nil, fmt.Errorf("cron day-of-week: %w", err)
	}
	c.domRestricted = f[2] != "*" && f[2] != "?"
	c.dowRestricted = f[4] != "*" && f[4] != "?"
	return c, nil
}

func parseCronField(field string, min, max int, names map[string]int) ([64]bool, error) {
	var out [64]bool
	field = strings.TrimSpace(strings.ToLower(field))
	if field == "" {
		return out, fmt.Errorf("empty field")
	}
	parseV := func(s string) (int, error) {
		if names != nil {
			if v, ok := names[s]; ok {
				if s == "sun" || (min <= v && v <= max) {
					return v, nil
				}
			}
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("bad value %q", s)
		}
		if n < min || n > max {
			if names != nil && max == 6 && n == 7 {
				return 7, nil // cron Sunday alias
			}
			return 0, fmt.Errorf("value %d out of range %d..%d", n, min, max)
		}
		return n, nil
	}
	for _, part := range strings.Split(field, ",") {
		step := 1
		base := part
		if i := strings.Index(part, "/"); i >= 0 {
			base = part[:i]
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return out, fmt.Errorf("bad step in %q", part)
			}
			step = n
		}
		lo, hi := min, max
		if base != "*" && base != "?" {
			if i := strings.Index(base, "-"); i >= 0 {
				a, err := parseV(base[:i])
				if err != nil {
					return out, err
				}
				b, err := parseV(base[i+1:])
				if err != nil {
					return out, err
				}
				// dow 7 = Sunday
				if names != nil && max == 6 && base[i+1:] == "7" {
					b = 0
				}
				if a > b {
					return out, fmt.Errorf("range %q reversed", base)
				}
				lo, hi = a, b
			} else {
				v, err := parseV(base)
				if err != nil {
					return out, err
				}
				// dow allows 7 = Sunday
				if names != nil && max == 6 && base == "7" {
					v = 0
				}
				lo, hi = v, v
			}
		}
		for v := lo; v <= hi; v += step {
			if v == 7 && names != nil && max == 6 {
				out[0] = true
				continue
			}
			out[v] = true
		}
	}
	return out, nil
}

func (c *cronSpec) matches(t time.Time) bool {
	if !c.min[t.Minute()] || !c.hour[t.Hour()] || !c.month[int(t.Month())] {
		return false
	}
	domOK := c.dom[t.Day()]
	dowOK := c.dow[int(t.Weekday())]
	if c.domRestricted && c.dowRestricted {
		return domOK || dowOK
	}
	return domOK && dowOK
}

func (c *cronSpec) next(after time.Time) time.Time {
	t := after.In(c.loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(2, 0, 0)
	for t.Before(limit) {
		if c.matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

// ── systemd OnCalendar subset: [DOW] [[YYYY-]MM-DD|*-*-*] HH:MM[:SS] ────

type oncalSpec struct {
	weekdays   map[int]bool // nil = any day
	hours      []int        // nil + allHours = every hour
	minute     int
	minuteStep int
	second     int
	allHours   bool
	explicit   []int // explicit seconds-of-day list (e.g. 09:00:00,18:30:00)
}

func parseOnCalendar(expr string) (*oncalSpec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) == 0 {
		return nil, fmt.Errorf("oncalendar: empty spec")
	}
	oc := &oncalSpec{}
	// optional weekday prefix (Mon..Fri or Mon,Tue) or date token *-*-*
	if len(fields) >= 2 && (strings.ContainsAny(fields[0], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")) && !strings.Contains(fields[0], ":") {
		wd, ok := parseWeekdays(strings.ToLower(fields[0]))
		if ok {
			oc.weekdays = wd
			fields = fields[1:]
		}
	}
	if len(fields) >= 2 && !strings.Contains(fields[0], ":") {
		// date component: accept *-*-*, *-MM-DD, YYYY-MM-DD (day unrestricted here)
		if !strings.Contains(fields[0], "-") && fields[0] != "*" {
			return nil, fmt.Errorf("oncalendar date %q", fields[0])
		}
		fields = fields[1:]
	}
	if len(fields) != 1 {
		return nil, fmt.Errorf("oncalendar %q: unsupported shape", expr)
	}
	tf := fields[0]
	if strings.Contains(tf, ",") {
		for _, part := range strings.Split(tf, ",") {
			sub, serr := parseOnCalendar(strings.TrimSpace(part))
			if serr != nil {
				return nil, serr
			}
			oc.explicit = append(oc.explicit, sub.timesFor()...)
		}
		return oc, nil
	}
	if tf == "*" || strings.HasPrefix(tf, "*:") {
		// every hour (optionally minute/step) e.g. *:00/15 or *:MM
		oc.allHours = true
		rest := strings.TrimPrefix(tf, "*")
		if rest == "" {
			oc.minute = 0
			return oc, nil
		}
		rest = strings.TrimPrefix(rest, ":")
		if i := strings.Index(rest, "/"); i >= 0 {
			n, err := strconv.Atoi(rest[i+1:])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("oncalendar %q: bad minute step", tf)
			}
			oc.minuteStep = n
			rest = rest[:i]
		}
		m, err := strconv.Atoi(rest)
		if err != nil || m < 0 || m > 59 {
			return nil, fmt.Errorf("oncalendar %q: bad minute", tf)
		}
		oc.minute = m
		return oc, nil
	}
	parts := strings.Split(tf, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("oncalendar time %q: expected HH:MM[:SS]", tf)
	}
	for _, hs := range strings.Split(parts[0], ",") {
		h, err := strconv.Atoi(hs)
		if err != nil || h < 0 || h > 23 {
			return nil, fmt.Errorf("oncalendar hour %q", parts[0])
		}
		oc.hours = append(oc.hours, h)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return nil, fmt.Errorf("oncalendar minute %q", parts[1])
	}
	oc.minute = m
	if len(parts) == 3 {
		sec, err := strconv.Atoi(parts[2])
		if err != nil || sec < 0 || sec > 59 {
			return nil, fmt.Errorf("oncalendar second %q", parts[2])
		}
		oc.second = sec
	}
	return oc, nil
}

func parseWeekdays(s string) (map[int]bool, bool) {
	s = strings.ReplaceAll(s, "..", "-")
	out := map[int]bool{}
	for _, part := range strings.Split(s, ",") {
		if strings.Contains(part, "-") {
			ab := strings.SplitN(part, "-", 2)
			a, ok1 := weekdayNum(ab[0])
			b, ok2 := weekdayNum(ab[1])
			if !ok1 || !ok2 {
				return nil, false
			}
			for d := a; ; d = (d + 1) % 7 {
				out[d] = true
				if d == b {
					break
				}
			}
			continue
		}
		d, ok := weekdayNum(part)
		if !ok {
			return nil, false
		}
		out[d] = true
	}
	return out, len(out) > 0
}

func weekdayNum(s string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "mon", "monday":
		return int(time.Monday), true
	case "tue", "tuesday":
		return int(time.Tuesday), true
	case "wed", "wednesday":
		return int(time.Wednesday), true
	case "thu", "thursday":
		return int(time.Thursday), true
	case "fri", "friday":
		return int(time.Friday), true
	case "sat", "saturday":
		return int(time.Saturday), true
	case "sun", "sunday":
		return int(time.Sunday), true
	}
	return 0, false
}

func (o *oncalSpec) timesFor() []int { // seconds of day
	if len(o.explicit) > 0 {
		sort.Ints(o.explicit)
		return o.explicit
	}
	hours := o.hours
	if o.allHours {
		hours = make([]int, 24)
		for i := range hours {
			hours[i] = i
		}
	}
	if len(hours) == 0 {
		hours = []int{0}
	}
	mins := []int{o.minute}
	if o.minuteStep > 0 {
		mins = nil
		for m := o.minute; m < 60; m += o.minuteStep {
			mins = append(mins, m)
		}
	}
	out := make([]int, 0, len(hours)*len(mins))
	for _, h := range hours {
		for _, m := range mins {
			out = append(out, h*3600+m*60+o.second)
		}
	}
	sort.Ints(out)
	return out
}

func (o *oncalSpec) next(after time.Time) time.Time {
	loc := after.Location()
	times := o.timesFor()
	day := after.In(loc)
	y, mo, d := day.Date()
	start := time.Date(y, mo, d, 0, 0, 0, 0, loc)
	for i := 0; i < 800; i++ {
		cur := start.AddDate(0, 0, i)
		if o.weekdays != nil && !o.weekdays[int(cur.Weekday())] {
			continue
		}
		for _, sec := range times {
			cand := cur.Add(time.Duration(sec) * time.Second)
			if cand.After(after) {
				return cand
			}
		}
	}
	return time.Time{}
}

// ── evaluation: unknown → healthy → late → down → recovered ──────────────

// Status is the evaluated heartbeat phase for one watch at a given instant.
type Status struct {
	Phase      string    // unknown | healthy | late | down
	ExpectedAt time.Time // first expected beat (late starts here)
	Deadline   time.Time // down starts here (after grace / missed-N)
	NextAt     time.Time // next beat after the deadline (for display/tests)
}

// Evaluate computes the watch phase from its persisted last beat and
// schedule; it never mutates state. Never-beaten watches stay unknown
// (first-beat rule: a freshly configured source must not page on day one).
func Evaluate(w store.HeartbeatWatch, now time.Time) Status {
	if w.LastBeatMS == 0 {
		return Status{Phase: "unknown"}
	}
	last := time.UnixMilli(w.LastBeatMS)
	missed := w.MissedN
	if missed <= 0 {
		missed = 1
	}
	grace := time.Duration(w.GraceS) * time.Second
	sched, err := ParseSchedule(w.Schedule, w.Timezone, w.TimeoutS)
	if err != nil || sched == nil {
		// legacy fallback when a malformed schedule slipped past validation
		if w.TimeoutS <= 0 {
			return Status{Phase: "unknown"}
		}
		sched = &Schedule{Kind: "interval", Interval: time.Duration(w.TimeoutS) * time.Second, Loc: time.Local}
	}
	if sched.Kind == "interval" {
		first := last.Add(sched.Interval)
		deadline := last.Add(sched.Interval * time.Duration(missed)).Add(grace)
		st := Status{ExpectedAt: first, Deadline: deadline, NextAt: deadline}
		switch {
		case now.After(deadline):
			st.Phase = "down"
		case now.After(first):
			st.Phase = "late"
		default:
			st.Phase = "healthy"
		}
		return st
	}
	first := sched.Next(last)
	if first.IsZero() {
		return Status{Phase: "healthy"}
	}
	nth := first
	for i := 1; i < missed; i++ {
		next := sched.Next(nth)
		if next.IsZero() {
			break
		}
		nth = next
	}
	deadline := nth.Add(grace)
	st := Status{ExpectedAt: first, Deadline: deadline, NextAt: deadline}
	switch {
	case now.After(deadline):
		st.Phase = "down"
	case now.After(first):
		st.Phase = "late"
	default:
		st.Phase = "healthy"
	}
	return st
}
