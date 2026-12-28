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
