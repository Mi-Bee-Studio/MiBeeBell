// Package muteinterval evaluates named mute time intervals (#130): a daily
// HH:MM-HH:MM window in an IANA timezone with optional exception dates
// (YYYY-MM-DD local dates in that timezone). Shared by silences and
// subscription quiet hours so both surfaces use one definition.
package muteinterval

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Validate checks the window syntax (HH:MM-HH:MM, wraps midnight), the
// timezone name and exception dates.
func Validate(cronExpr, tz string, exceptions []string) error {
	if _, _, err := SplitWindow(cronExpr); err != nil {
		return err
	}
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return fmt.Errorf("timezone %q: %w", tz, err)
		}
	}
	for _, d := range exceptions {
		if _, err := time.ParseInLocation("2006-01-02", d, time.UTC); err != nil {
			return fmt.Errorf("exception %q must be YYYY-MM-DD", d)
		}
	}
	return nil
}

// SplitWindow parses "HH:MM-HH:MM" into minutes of day.
func SplitWindow(s string) (int, int, error) {
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("bad daily window %q (expected HH:MM-HH:MM)", s)
	}
	a, err := parseHM(parts[0])
	if err != nil {
		return 0, 0, err
	}
	b, err := parseHM(parts[1])
	if err != nil {
		return 0, 0, err
	}
	return a, b, nil
}

func parseHM(s string) (int, error) {
	ps := strings.SplitN(strings.TrimSpace(s), ":", 2)
	if len(ps) != 2 {
		return 0, fmt.Errorf("bad time %q (expected HH:MM)", s)
	}
	h, e1 := strconv.Atoi(ps[0])
	m, e2 := strconv.Atoi(ps[1])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("bad time %q (expected HH:MM)", s)
	}
	return h*60 + m, nil
}

// Active reports whether now falls inside the window. Empty timezone uses
// time.Local. Exception dates are matched in the window's local date.
func Active(cronExpr, tz string, exceptions []string, now time.Time) bool {
	loc := time.Local
	if tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	start, end, err := SplitWindow(cronExpr)
	if err != nil {
		return false
	}
	lt := now.In(loc)
	day := lt.Format("2006-01-02")
	for _, ex := range exceptions {
		if ex == day {
			return false
		}
	}
	m := lt.Hour()*60 + lt.Minute()
	if start <= end {
		return m >= start && m < end
	}
	return m >= start || m < end
}
