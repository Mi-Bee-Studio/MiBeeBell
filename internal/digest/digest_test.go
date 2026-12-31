package digest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "dg.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func TestDayWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 5, 9, 30, 0, 0, loc)
	from, to := DayWindow(now, loc)
	assert.Equal(t, "2026-11-04 00:00:00", time.UnixMilli(from).In(loc).Format("2006-01-02 15:04:05"))
	assert.Equal(t, "2026-11-05 00:00:00", time.UnixMilli(to).In(loc).Format("2006-01-02 15:04:05"))
	assert.Equal(t, int64(24*3600*1000), to-from)
}

func TestShouldSend(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := Config{Enabled: true, Hour: 8, Channels: []string{"scout"}}
	at := func(h int) time.Time { return time.Date(2026, 11, 5, h, 1, 0, 0, loc) }

	assert.False(t, ShouldSend(cfg, at(7), loc, ""), "未到点")
	assert.True(t, ShouldSend(cfg, at(8), loc, ""), "到点未发")
	assert.False(t, ShouldSend(cfg, at(9), loc, "2026-11-05"), "同日已发")
	assert.True(t, ShouldSend(cfg, at(9), loc, "2026-11-04"), "昨日发过=今日未发")
	assert.False(t, ShouldSend(Config{Enabled: true, Hour: 8}, at(9), loc, ""), "无渠道不发")
}

func mkNotif(sev, src, title string, at time.Time) store.Notification {
	return store.Notification{ID: title, Severity: sev, Source: src, Title: title, CreatedAt: at}
}

func TestBuild(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 4, 0, 0, 0, 0, loc)
	rows := []store.Notification{
		mkNotif("critical", "mibee-nvr", "摄像头离线", time.Date(2026, 11, 4, 23, 0, 0, 0, loc)),
		mkNotif("error", "mibee-nvr", "拾音器失联", time.Date(2026, 11, 4, 12, 0, 0, 0, loc)),
		mkNotif("info", "backup", "任务完成", time.Date(2026, 11, 4, 8, 0, 0, 0, loc)),
	}

	msg := Build(Config{}, rows, day, loc)
	require.NotNil(t, msg)
	assert.Contains(t, msg.Title, "日报 11-04：3 条告警（2 严重）")
	assert.Contains(t, msg.Body, "critical 1 / error 1 / info 1")
	assert.Contains(t, msg.Body, "mibee-nvr 2")
	assert.Contains(t, msg.Body, "23:00 摄像头离线（mibee-nvr）")

	// below min count → nil
	assert.Nil(t, Build(Config{MinCount: 5}, rows, day, loc))
	// quiet day, no severe rows → 安心文案
	quiet := Build(Config{}, []store.Notification{mkNotif("info", "x", "ok", day)}, day, loc)
	require.NotNil(t, quiet)
	assert.Contains(t, quiet.Body, "安心的一天")
}

// Recoveries are not alerts: they leave the alert / severity / source
// counts and the severe list, and are reported on their own — before the
// fix a fault and its recovery read "2 条告警（2 严重）" with the recovery
// listed under 严重条目.
func TestBuildExcludesRecoveries(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 6, 0, 0, 0, 0, loc)
	rec := mkNotif("error", "mibee-nvr", "心跳恢复", time.Date(2026, 11, 6, 19, 43, 0, 0, loc))
	rec.Resolved = true
	rows := []store.Notification{
		rec,
		mkNotif("error", "mibee-nvr", "心跳超时", time.Date(2026, 11, 6, 19, 41, 0, 0, loc)),
		mkNotif("info", "backup", "任务完成", time.Date(2026, 11, 6, 8, 0, 0, 0, loc)),
	}
	msg := Build(Config{}, rows, day, loc)
	require.NotNil(t, msg)
	assert.Contains(t, msg.Title, "日报 11-06：2 条告警（1 严重）")
	assert.Contains(t, msg.Body, "共 3 条通知（2 条告警、1 条恢复）")
	assert.Contains(t, msg.Body, "error 1 / info 1", "the recovery is not a severity count")
	assert.Contains(t, msg.Body, "19:41 心跳超时")
	assert.NotContains(t, msg.Body, "心跳恢复", "a recovery is not a severe item")

	// a day of recoveries only is still a notification day, but a quiet one
	onlyRec := Build(Config{}, []store.Notification{rec}, day, loc)
	require.NotNil(t, onlyRec)
	assert.Contains(t, onlyRec.Title, "0 条告警")
	assert.Contains(t, onlyRec.Body, "安心的一天")
}

// The digest speaks the deployment's language (render.default_lang)
// instead of always Chinese.
func TestBuildEnglish(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 6, 0, 0, 0, 0, loc)
	rec := mkNotif("error", "mibee-nvr", "heartbeat back", time.Date(2026, 11, 6, 19, 43, 0, 0, loc))
	rec.Resolved = true
	rows := []store.Notification{rec,
		mkNotif("critical", "mibee-nvr", "camera offline", time.Date(2026, 11, 6, 23, 0, 0, 0, loc))}

	msg := Build(Config{Lang: "en-US"}, rows, day, loc)
	require.NotNil(t, msg)
	assert.Equal(t, "en-US", msg.Lang)
	assert.Contains(t, msg.Title, "MiBeeBell digest 11-06 — alerts: 1 (severe: 1)")
	assert.Contains(t, msg.Body, "Yesterday (2026-11-06) — notifications: 2 (alerts: 1, recovered: 1).")
	assert.Contains(t, msg.Body, "Severe items:")
	assert.Contains(t, msg.Body, "23:00 camera offline (mibee-nvr)")
	assert.NotContains(t, msg.Body, "严重")

	quiet := Build(Config{Lang: "en-US"}, []store.Notification{mkNotif("info", "x", "ok", day)}, day, loc)
	require.NotNil(t, quiet)
	assert.Contains(t, quiet.Body, "No severe items")

	assert.Equal(t, "zh-CN", Build(Config{Lang: "fr-FR"}, rows, day, loc).Lang, "unknown → product default")
}

func TestSend(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)

	rows := []store.Channel{
		{Name: "live", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"` + srv.URL + `"}`},
		{Name: "ghost", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"http://192.0.2.1:1/x"}`},
		{Name: "off", Type: "webhook", Enabled: false, ConfigJSON: `{"url":"` + srv.URL + `"}`},
	}
	msg := Build(Config{}, []store.Notification{mkNotif("error", "s", "t", time.Now())}, time.Now(), nil)
	require.NotNil(t, msg)
	sent := Send(context.Background(), rows, []string{"live", "ghost", "off", "missing"}, *msg)
	assert.Equal(t, 1, sent, "只有 live 送达（坏/禁用/不存在跳过）")
	require.Len(t, bodies, 1)
	assert.Contains(t, bodies[0], "MiBeeBell 日报")
}

// Runner end-to-end: yesterday's rows in, digest delivered to the live
// channel, delivery-once recorded, second tick silent, manual bypasses.
func TestRunnerDeliveryOnce(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "sink", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"` + srv.URL + `"}`}))

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 5, 8, 5, 0, 0, loc)
	yday := time.Date(2026, 11, 4, 10, 0, 0, 0, loc)
	// notifications reference events (FK) — insert the parent row first
	ev := &bellapi.Event{ID: "ev-digest-1", Source: "mibee-nvr", Type: "health.lost",
		Severity: "error", Title: "离线", DedupKey: "dk1", FiredAt: yday}
	require.NoError(t, db.InsertEvent(ctx, ev))
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{
		ID: "n1", EventID: ev.ID, Severity: "error", Source: "mibee-nvr", Title: "离线", CreatedAt: yday,
	}))

	live := Config{Enabled: true, Hour: 8, Channels: []string{"sink"}, MinCount: 1}
	runner := NewRunner(db, "Asia/Shanghai", slog.Default(), func() Config { return live }).
		WithClock(func() time.Time { return now })

	runner.Tick(ctx, false)
	require.Equal(t, 1, hits, "首次到点送达")

	// delivery-once: later ticks the same day stay silent
	now = now.Add(time.Hour)
	runner.Tick(ctx, false)
	assert.Equal(t, 1, hits)

	// manual test-send bypasses the slot without consuming it
	runner.Tick(ctx, true)
	assert.Equal(t, 2, hits)

	day, err := db.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Equal(t, "2026-11-05", day, "manual 不占用当日槽位……")
}

// Invalid tz falls back to local (warn, not fatal); Run exits on cancel;
// the notable list truncates at 10 and Send skips unknown channel types.
func TestEdgeBranches(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()

	// invalid timezone → local, no panic
	r := NewRunner(db, "No/Such_Zone", slog.Default(), func() Config { return Config{} })
	require.NotNil(t, r)
	assert.Equal(t, time.Local, r.loc)

	// Run() exits promptly on context cancel
	ctx2, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(ctx2); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit on cancel")
	}

	// notable list caps at 10
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 4, 0, 0, 0, 0, loc)
	rows := make([]store.Notification, 12)
	for i := range rows {
		rows[i] = mkNotif("error", "s", fmt.Sprintf("条目%02d", i), day.Add(time.Duration(i)*time.Minute))
	}
	msg := Build(Config{}, rows, day, loc)
	require.NotNil(t, msg)
	assert.Equal(t, 10, strings.Count(msg.Body, "· "), "严重条目最多 10 条")

	// Send skips a channel whose type cannot be built
	sent := Send(ctx, []store.Channel{{Name: "weird", Type: "no-such-type", Enabled: true, ConfigJSON: `{}`}},
		[]string{"weird"}, *msg)
	assert.Equal(t, 0, sent)
}

// TestTickResultReporting pins the honest test-button contract: Tick must
// report skipped+reason (not only log it) so the settings test endpoint can
// answer what actually happened instead of an unconditional "sent".
func TestTickResultReporting(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 6, 20, 0, 0, 0, loc)
	clk := now
	r := NewRunner(db, "Asia/Shanghai", slog.Default(), func() Config {
		return Config{Enabled: true, Hour: 8, MinCount: 0, Channels: []string{"sink"}}
	}).WithClock(func() time.Time { return clk })

	// empty yesterday window → min_count, never a silent "sent"
	res := r.Tick(ctx, true)
	assert.False(t, res.Sent)
	assert.Equal(t, "min_count", res.Skipped)
	assert.Zero(t, res.Count)

	// window now has a notification but no channels exist → no_channel
	yday := time.Date(2026, 11, 5, 10, 0, 0, 0, loc)
	ev := &bellapi.Event{ID: "ev-tickres-1", Source: "mibee-nvr", Type: "health.lost",
		Severity: "error", Title: "离线", DedupKey: "dk-tr", FiredAt: yday}
	require.NoError(t, db.InsertEvent(ctx, ev))
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{
		ID: "n-tr1", EventID: ev.ID, Severity: "error", Source: "mibee-nvr", Title: "离线", CreatedAt: yday}))
	res = r.Tick(ctx, true)
	assert.False(t, res.Sent)
	assert.Equal(t, "no_channel", res.Skipped)
	assert.Equal(t, 1, res.Count)

	// scheduled (non-manual) run before the due hour → not_due
	clk = time.Date(2026, 11, 6, 7, 0, 0, 0, loc)
	res = r.Tick(ctx, false)
	assert.Equal(t, "not_due", res.Skipped)
}

// A quiet yesterday below min_count is final once the due hour is reached:
// record the day as handled so the minute loop does not re-query and log
// "digest skipped (below min count)" for the rest of the day (267 lines on
// 2026-12-29). Also keep the log honest when no channel was reached.
func TestScheduledQuietDayHandledOnceAndFailureLog(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	clk := time.Date(2026, 11, 6, 9, 0, 0, 0, loc)
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := Config{Enabled: true, Hour: 8, MinCount: 5, Channels: []string{"sink"}}
	r := NewRunner(db, "Asia/Shanghai", log, func() Config { return cfg }).WithClock(func() time.Time { return clk })

	res := r.Tick(ctx, false)
	assert.Equal(t, "min_count", res.Skipped)
	day, err := db.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Equal(t, "2026-11-06", day, "quiet day is handled once")

	buf.Reset()
	res = r.Tick(ctx, false)
	assert.Equal(t, "not_due", res.Skipped)
	assert.Empty(t, buf.String(), "handled quiet day must not log again")

	// Due day with a notification but a channel that cannot send: no misleading
	// "delivered" log, and the day stays unhandled for retry.
	db2 := openDB(t)
	yday := time.Date(2026, 11, 5, 10, 0, 0, 0, loc)
	require.NoError(t, db2.InsertEvent(ctx, &bellapi.Event{ID: "ev-fail-1", Source: "mibee-nvr", Type: "health.lost",
		Severity: "error", Title: "离线", DedupKey: "dk-fail", FiredAt: yday}))
	require.NoError(t, db2.InsertNotification(ctx, &store.Notification{
		ID: "n-fail-1", EventID: "ev-fail-1", Severity: "error", Source: "mibee-nvr", Title: "离线", CreatedAt: yday}))
	require.NoError(t, db2.InsertChannel(ctx, &store.Channel{
		Name: "sink", Type: "webhook", Enabled: true, ConfigJSON: `{"url":"http://127.0.0.1:1/unreachable"}`}))
	var fbuf strings.Builder
	flog := slog.New(slog.NewTextHandler(&fbuf, nil))
	failCfg := cfg
	failCfg.MinCount = 1
	fr := NewRunner(db2, "Asia/Shanghai", flog, func() Config { return failCfg }).WithClock(func() time.Time { return clk })
	res = fr.Tick(ctx, false)
	assert.Equal(t, "no_channel", res.Skipped)
	assert.Contains(t, fbuf.String(), "digest delivery failed")
	assert.NotContains(t, fbuf.String(), "digest delivered")
	day, err = db2.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Empty(t, day, "failed delivery retries on a later tick")
}
