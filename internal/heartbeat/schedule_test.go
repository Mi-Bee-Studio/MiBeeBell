package heartbeat

import (
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #128 acceptance: cron "daily 09:00 + 30m grace" obeys timezone switches,
// never alerts before the first beat, and walks healthy → late → down.
func TestCronScheduleTimezoneGraceStateMachine(t *testing.T) {
	sched, err := ParseSchedule("cron:0 9 * * *", "Asia/Shanghai", 0)
	require.NoError(t, err)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	// last beat yesterday 09:00 CST; next expected today 09:00 CST
	last := time.Date(2026, 12, 28, 9, 0, 0, 0, loc)
	w := store.HeartbeatWatch{Source: "nvr", Name: "nvr", Schedule: "cron:0 9 * * *", Timezone: "Asia/Shanghai", GraceS: 1800, MissedN: 1, LastBeatMS: last.UnixMilli(), State: store.HeartbeatOK}

	// never-beat watch stays unknown (no day-one page)
	never := w
	never.LastBeatMS = 0
	assert.Equal(t, "unknown", Evaluate(never, last.Add(72*time.Hour)).Phase)

	// 08:00 CST → healthy
	assert.Equal(t, "healthy", Evaluate(w, time.Date(2026, 12, 29, 8, 0, 0, 0, loc)).Phase)
	// 09:05 CST → missed the 09:00 beat, inside 30m grace → late
	assert.Equal(t, "late", Evaluate(w, time.Date(2026, 12, 29, 9, 5, 0, 0, loc)).Phase)
	// 09:31 CST → grace expired → down
	st := Evaluate(w, time.Date(2026, 12, 29, 9, 31, 0, 0, loc))
	assert.Equal(t, "down", st.Phase)
	assert.Equal(t, time.Date(2026, 12, 29, 9, 30, 0, 0, loc), st.Deadline)

	// Timezone switch: the same UTC instant is 10:05 in Tokyo (JST), so the
	// 09:00 JST deadline + grace has already passed → down.
	wJST := w
	wJST.Timezone = "Asia/Tokyo"
	atCST1005 := time.Date(2026, 12, 29, 10, 5, 0, 0, loc)
	assert.Equal(t, "down", Evaluate(wJST, atCST1005).Phase, "09:00 JST + 30m grace elapsed at 10:05 CST")
	_ = sched
}

func TestMissedNAndOnCalendar(t *testing.T) {
	loc, _ := time.LoadLocation("UTC")
	last := time.Date(2026, 12, 29, 0, 0, 0, 0, loc)
	// interval 5m, tolerate 2 missed beats: down after 2*5m, late after 1*5m
	w := store.HeartbeatWatch{TimeoutS: 300, MissedN: 2, LastBeatMS: last.UnixMilli(), State: store.HeartbeatOK}
	assert.Equal(t, "healthy", Evaluate(w, last.Add(4*time.Minute)).Phase)
	assert.Equal(t, "late", Evaluate(w, last.Add(6*time.Minute)).Phase)
	assert.Equal(t, "down", Evaluate(w, last.Add(10*time.Minute+time.Second)).Phase)

	oc, err := ParseSchedule("oncalendar:Mon..Fri *-*-* 09:00:00", "UTC", 0)
	require.NoError(t, err)
	// 2026-12-28 is a Monday; after Friday 10:00 next is Monday 09:00
	fri := time.Date(2026, 12, 25, 10, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 28, 9, 0, 0, 0, loc), oc.Next(fri))
	oc2, err := ParseSchedule("hourly", "UTC", 0)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 29, 1, 0, 0, 0, loc), oc2.Next(last.Add(30*time.Minute)))
	// invalid expressions rejected
	_, err = ParseSchedule("cron:bad", "", 0)
	assert.Error(t, err)
	_, err = ParseSchedule("interval:nope", "", 0)
	assert.Error(t, err)
	_, err = ParseSchedule("bogus", "", 0)
	assert.Error(t, err)
	_, err = ParseSchedule("cron:0 9 * * *", "Mars/Olympus", 0)
	assert.Error(t, err)
}

func TestScheduleCoverage(t *testing.T) {
	// ParseSchedule variants
	loc := time.UTC
	for _, spec := range []string{"", "interval:90s", "interval:120", "cron:*/15 9-17 * jan-mar mon-fri", "0 0 * * 7", "oncalendar:*-*-* 09:00", "OnCalendar=Mon..Fri *-*-* 09:00:00,18:30:00", "hourly", "daily", "weekly", "*-*-* 09:00"} {
		s, err := ParseSchedule(spec, "UTC", 300)
		if spec == "" || spec == "interval:90s" || spec == "interval:120" {
			require.NoError(t, err, spec)
			assert.Equal(t, "interval", s.Kind)
		} else if err != nil {
			// bare "*-*-* 09:00" may be rejected if no colon-space? ensure handled
			t.Fatalf("spec %q: %v", spec, err)
		}
	}
	if s, err := ParseSchedule("", "", 0); err != nil || s != nil {
		t.Fatalf("empty disabled schedule should be nil: %v %v", s, err)
	}
	for _, bad := range []string{"interval:0s", "interval:abc", "cron:bad", "cron:60 0 * * *", "cron:0 24 * * *", "cron:0 9 * 13 *", "cron:0 9 * * 8", "cron:0 9 * *", "oncalendar:99:00", "oncalendar:24:00", "oncalendar:09:99", "oncalendar:09:00:99", "oncalendar:Mon..Bad *-*-* 09:00", "oncalendar:*-*-* 09:00 extra", "oncalendar:", "bogus"} {
		if _, err := ParseSchedule(bad, "", 0); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	if _, err := ParseSchedule("cron:0 9 * * *", "Not/AZone", 0); err == nil {
		t.Fatal("bad tz should error")
	}

	// cron matching: steps, ranges, names, dom/dow OR
	c, err := ParseSchedule("cron:*/30 9-10 * * mon-fri", "UTC", 0)
	require.NoError(t, err)
	// 2026-12-28 is Monday
	base := time.Date(2026, 12, 28, 9, 1, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 28, 9, 30, 0, 0, loc), c.Next(base))
	assert.Equal(t, time.Date(2026, 12, 28, 10, 0, 0, 0, loc), c.Next(time.Date(2026, 12, 28, 9, 45, 0, 0, loc)))
	// restricted dom OR dow
	c2, err := ParseSchedule("cron:0 0 15 * mon", "UTC", 0)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 28, 0, 0, 0, 0, loc), c2.Next(time.Date(2026, 12, 27, 12, 0, 0, 0, loc)))

	// oncalendar: hourly every 15 minutes step & days
	oc, err := ParseSchedule("oncalendar:*-*-* *:00/15", "UTC", 0)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 28, 9, 15, 0, 0, loc), oc.Next(time.Date(2026, 12, 28, 9, 1, 0, 0, loc)))
	oc2, err := ParseSchedule("oncalendar:*-*-* 23:30,00:30", "UTC", 0)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 29, 0, 30, 0, 0, loc), oc2.Next(time.Date(2026, 12, 28, 23, 45, 0, 0, loc)))

	// Evaluate variants
	w := store.HeartbeatWatch{TimeoutS: 300, LastBeatMS: base.UnixMilli(), State: store.HeartbeatOK}
	assert.Equal(t, "healthy", Evaluate(w, base.Add(time.Minute)).Phase)
	badSched := w
	badSched.Schedule = "bogus"
	badSched.TimeoutS = 0
	assert.Equal(t, "unknown", Evaluate(badSched, base.Add(time.Hour)).Phase)
	badSched.TimeoutS = 60
	assert.Equal(t, "down", Evaluate(badSched, base.Add(2*time.Minute)).Phase)
	// cron with missed N=2: late after first missed, down after second
	wc := store.HeartbeatWatch{Source: "s", Schedule: "cron:0 9 * * *", Timezone: "UTC", GraceS: 0, MissedN: 2, LastBeatMS: time.Date(2026, 12, 28, 9, 0, 0, 0, loc).UnixMilli(), State: store.HeartbeatOK}
	assert.Equal(t, "late", Evaluate(wc, time.Date(2026, 12, 29, 9, 1, 0, 0, loc)).Phase)
	assert.Equal(t, "down", Evaluate(wc, time.Date(2026, 12, 30, 9, 1, 0, 0, loc)).Phase)
	// oncalendar next not found (impossible) → healthy safe
	gone := &Schedule{Kind: "oncalendar", Loc: loc, oncal: &oncalSpec{weekdays: map[int]bool{}, hours: []int{0}}}
	assert.True(t, gone.Next(base).IsZero())
	assert.True(t, (*Schedule)(nil).Next(base).IsZero())
}
