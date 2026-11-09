package subscription

import (
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var cst = time.FixedZone("CST", 8*3600)

func at(hhmm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2026-11-09 "+hhmm, cst)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseQuietHours(t *testing.T) {
	s, e, err := ParseQuietHours("23:00-07:30")
	require.NoError(t, err)
	assert.Equal(t, 23*60, s)
	assert.Equal(t, 7*60+30, e)
	_, _, err = ParseQuietHours(" 9:05 - 17:00 ")
	require.NoError(t, err, "spaces and single-digit hours are fine")
	for _, bad := range []string{"", "23:00", "24:00-07:00", "23:60-07:00", "aa:bb-07:00", "23:00-7"} {
		_, _, err := ParseQuietHours(bad)
		assert.Error(t, err, bad)
	}
}

func TestInQuietHours(t *testing.T) {
	cases := []struct {
		window string
		now    string
		want   bool
	}{
		{"23:00-07:00", "23:00", true},
		{"23:00-07:00", "02:00", true},
		{"23:00-07:00", "06:59", true},
		{"23:00-07:00", "07:00", false}, // the end is exclusive
		{"23:00-07:00", "12:00", false},
		{"09:00-17:00", "12:00", true},
		{"09:00-17:00", "08:59", false},
		{"00:00-00:00", "03:00", false}, // empty window
		{"", "03:00", false},
		{"garbage", "03:00", false}, // a broken window never silences anyone
	}
	for _, c := range cases {
		assert.Equal(t, c.want, InQuietHours(c.window, at(c.now)), "%s @ %s", c.window, c.now)
	}
}

func sub(mod func(*store.Subscription)) store.Subscription {
	s := store.Subscription{
		ID: 1, Name: "张三", Match: rule.Match{Source: "nvr"}, Channel: "push",
		QuietHours: "23:00-07:00", CriticalBypass: true, QuietDigest: true,
		NotifyResolved: true, Enabled: true,
	}
	if mod != nil {
		mod(&s)
	}
	return s
}

func firingOf(sev string) (*store.Notification, *bellapi.Event) {
	ev := &bellapi.Event{ID: "e1", Source: "nvr", Type: "health.lost", Severity: sev, DedupKey: "k"}
	return &store.Notification{ID: "n1", EventID: ev.ID, Severity: sev}, ev
}

func noFiring() *bellapi.Event { return nil }

func TestDecideFiring(t *testing.T) {
	cases := []struct {
		name string
		s    store.Subscription
		sev  string
		now  string
		want string
	}{
		{"outside quiet hours: delivered", sub(nil), "warning", "12:00", store.RecipientDelivered},
		{"disabled: nothing", sub(func(s *store.Subscription) { s.Enabled = false }), "critical", "12:00", ""},
		{"selector misses: nothing", sub(func(s *store.Subscription) { s.Match.Source = "steward" }), "critical", "12:00", ""},
		{"quiet: critical breaks through", sub(nil), "critical", "02:00", store.RecipientDelivered},
		{"quiet: critical held when bypass off", sub(func(s *store.Subscription) { s.CriticalBypass = false }), "critical", "02:00", store.RecipientHeld},
		{"quiet: error always held, never dropped", sub(func(s *store.Subscription) { s.QuietDigest = false }), "error", "02:00", store.RecipientHeld},
		{"quiet: warning held for the summary", sub(nil), "warning", "02:00", store.RecipientHeld},
		{"quiet: info held for the summary", sub(nil), "info", "02:00", store.RecipientHeld},
		{"quiet: warning dropped when digest off", sub(func(s *store.Subscription) { s.QuietDigest = false }), "warning", "02:00", store.RecipientDropped},
		{"quiet: info dropped when digest off", sub(func(s *store.Subscription) { s.QuietDigest = false }), "info", "02:00", store.RecipientDropped},
		{"no quiet hours: always delivered", sub(func(s *store.Subscription) { s.QuietHours = "" }), "info", "02:00", store.RecipientDelivered},
	}
	for _, c := range cases {
		n, ev := firingOf(c.sev)
		assert.Equal(t, c.want, Decide(c.s, n, ev, at(c.now), noFiring), c.name)
	}
}

func TestDecideResolved(t *testing.T) {
	resolved := func(sev string, tags map[string]string) (*store.Notification, *bellapi.Event) {
		now := time.Now()
		ev := &bellapi.Event{ID: "r1", Source: "nvr", Type: "health.lost", Severity: sev, DedupKey: "k",
			Tags: tags, ResolvedAt: &now}
		return &store.Notification{ID: "n2", EventID: ev.ID, Severity: sev, Resolved: true}, ev
	}
	labFiring := func(sev string) func() *bellapi.Event {
		return func() *bellapi.Event {
			return &bellapi.Event{ID: "f1", Source: "nvr", Severity: sev, DedupKey: "k", Tags: map[string]string{"zone": "lab"}}
		}
	}
	lab := sub(func(s *store.Subscription) { s.Match = rule.Match{Tags: map[string]string{"zone": "lab"}} })

	n, ev := resolved("info", map[string]string{"zone": "lab"})
	assert.Equal(t, store.RecipientDelivered, Decide(lab, n, ev, at("12:00"), noFiring), "the recovery matches on its own")

	off := lab
	off.NotifyResolved = false
	assert.Empty(t, Decide(off, n, ev, at("12:00"), noFiring), "recoveries opted out")

	n, ev = resolved("info", nil) // the sender dropped the tags on recovery
	assert.Empty(t, Decide(lab, n, ev, at("12:00"), noFiring), "no alarm on record: nothing to close")
	assert.Equal(t, store.RecipientDelivered, Decide(lab, n, ev, at("12:00"), labFiring("error")),
		"whoever was told about the alarm hears the all-clear, even when the recovery itself no longer matches")

	// quiet hours: the all-clear travels with the urgency of the alarm it closes
	assert.Equal(t, store.RecipientDelivered, Decide(lab, n, ev, at("02:00"), labFiring("critical")),
		"a critical alarm woke them: its recovery reaches them too")
	assert.Equal(t, store.RecipientHeld, Decide(lab, n, ev, at("02:00"), labFiring("error")))
	nodigest := lab
	nodigest.QuietDigest = false
	assert.Equal(t, store.RecipientDropped, Decide(nodigest, n, ev, at("02:00"), labFiring("warning")),
		"a dropped warning's recovery is dropped alike")
}

func held(id int64, key, sev, title string, resolved bool, hhmm string) store.HeldItem {
	return store.HeldItem{ID: id, NotificationID: "n" + title, DedupKey: key, Severity: sev, Title: title,
		Source: "nvr", Resolved: resolved, CreatedAt: at(hhmm)}
}

func TestBuildSummaryZH(t *testing.T) {
	s := sub(nil)
	items := []store.HeldItem{
		held(1, "k1", "error", "机房温度过高", false, "01:12"),
		held(2, "k2", "warning", "磁盘使用率 85%", false, "02:30"),
		held(3, "k1", "error", "机房温度过高", true, "03:00"), // closes k1
		held(4, "k3", "info", "巡检完成", false, "04:00"),
		held(5, "k9", "error", "交换机掉线", true, "05:00"), // its alarm was delivered before the window
		held(6, "k4", "error", "NVR-01 离线", false, "06:10"),
	}
	msg := BuildSummary(s, items, "zh-CN", cst)
	assert.Equal(t, "🌙 免打扰汇总（23:00–07:00）：6 条", msg.Title)
	assert.Equal(t, bellapi.SeverityError, msg.Severity, "an unrecovered error is still open")
	assert.Equal(t, "zh-CN", msg.Lang)
	assert.Contains(t, msg.Body, "错误 2 · 警告 1 · 信息 1 · 恢复 2")
	assert.Contains(t, msg.Body, "· 01:12 [错误] 机房温度过高（nvr）✅ 已恢复")
	assert.Contains(t, msg.Body, "· 06:10 [错误] NVR-01 离线（nvr）")
	assert.Contains(t, msg.Body, "· 05:00 ✅ 已恢复：交换机掉线（nvr）")
	assert.NotContains(t, msg.Body, "03:00", "a recovery of a held alarm folds into its line")
	// errors first, then warnings, then info; recoveries without a held alarm last
	assert.Less(t, indexOf(msg.Body, "NVR-01"), indexOf(msg.Body, "磁盘"))
	assert.Less(t, indexOf(msg.Body, "磁盘"), indexOf(msg.Body, "巡检"))
	assert.Less(t, indexOf(msg.Body, "巡检"), indexOf(msg.Body, "交换机"))
}

func TestBuildSummaryEN(t *testing.T) {
	items := []store.HeldItem{
		held(1, "k1", "warning", "disk 85%", false, "01:00"),
		held(2, "k1", "warning", "disk 85%", true, "02:00"),
	}
	msg := BuildSummary(sub(nil), items, "en-US", cst)
	assert.Equal(t, "🌙 Quiet hours summary (23:00–07:00): 2 held", msg.Title)
	assert.Equal(t, bellapi.SeverityInfo, msg.Severity, "everything recovered: nothing open")
	assert.Contains(t, msg.Body, "warning 1 · recovered 1")
	assert.Contains(t, msg.Body, "· 01:00 [warning] disk 85% (nvr) ✅ recovered")
}

func TestBuildSummaryCapsLines(t *testing.T) {
	var items []store.HeldItem
	for i := 0; i < summaryMaxLines+5; i++ {
		items = append(items, held(int64(i), "k"+string(rune('a'+i)), "warning", "w", false, "01:00"))
	}
	msg := BuildSummary(sub(nil), items, "zh-CN", cst)
	assert.Contains(t, msg.Body, "…另有 5 条，详见通知中心。")
	en := BuildSummary(sub(nil), items, "en-US", cst)
	assert.Contains(t, en.Body, "…and 5 more in the notification center.")
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
