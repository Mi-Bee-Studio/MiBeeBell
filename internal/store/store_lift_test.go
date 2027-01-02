package store

// 覆盖率补强测试（2027-01-02）：补齐此前未被任何测试触达的查询路径与分支。
// 只覆盖包内已有行为，不改动生产代码；所有用例走 openTestDB 的临时文件 SQLite。

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedNotification 建一条事件 + 通知的最小链路（通知外键指向事件）。
func seedNotification(t *testing.T, db *DB, id, dedupKey, severity string, ruleID int64, createdAt time.Time) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "ev-" + id, Source: "scout", Type: "alert", Severity: severity,
		Title: "t", DedupKey: dedupKey, FiredAt: createdAt, CreatedAt: createdAt,
	}))
	require.NoError(t, db.InsertNotification(ctx, &Notification{
		ID: id, EventID: "ev-" + id, RuleID: ruleID, Severity: severity, Title: "t",
		CreatedAt: createdAt,
	}))
}

// TestTraceRecipientsAndEscalationsDrilldown 覆盖 #125 追踪下钻的两个只读查询：
// 通知的逐订阅人 fan-out 台账（LEFT JOIN 订阅名）与升级定时器列表。
func TestTraceRecipientsAndEscalationsDrilldown(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	seedNotification(t, db, "n-trace", "trace-k", bellapi.SeverityError, 7, now)
	sA := &Subscription{Name: "值班组", Channel: "ntfy", Enabled: true}
	require.NoError(t, db.InsertSubscription(ctx, sA))
	sB := &Subscription{Name: "远程组", Channel: "smtp", Enabled: true}
	require.NoError(t, db.InsertSubscription(ctx, sB))

	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-trace", SubscriptionID: sA.ID, DedupKey: "trace-k",
		Outcome: RecipientQueued, CreatedAt: now,
	}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-trace", SubscriptionID: sB.ID, DedupKey: "trace-k",
		Outcome: RecipientHeld, CreatedAt: now.Add(time.Second),
	}))

	rows, err := db.ListNotificationRecipients(ctx, "n-trace")
	require.NoError(t, err)
	require.Len(t, rows, 2, "fan-out ledger rows, oldest first")
	assert.Equal(t, sA.Name, rows[0].SubscriptionName, "subscription name via LEFT JOIN")
	assert.Equal(t, sA.ID, rows[0].SubscriptionID)
	assert.Equal(t, "trace-k", rows[0].DedupKey)
	assert.Equal(t, RecipientQueued, rows[0].Outcome)
	assert.Nil(t, rows[0].FlushedAt, "queued row not flushed yet")
	assert.Greater(t, rows[0].CreatedAt, int64(0), "ledger row carries a creation stamp")
	assert.Equal(t, sB.Name, rows[1].SubscriptionName)
	assert.Equal(t, RecipientHeld, rows[1].Outcome)

	// 把 held 行标记为已随静默摘要发出：flushed_at 落库，台账仍保留
	require.NoError(t, db.MarkRecipientsFlushed(ctx, []int64{rows[1].ID}, now.Add(time.Minute)))
	rows, err = db.ListNotificationRecipients(ctx, "n-trace")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.NotNil(t, rows[1].FlushedAt, "flushed row carries the stamp")
	assert.Nil(t, rows[0].FlushedAt)

	// 升级定时器：一条待触发、一条已触发
	e1 := &Escalation{NotificationID: "n-trace", DedupKey: "trace-k", DueAt: now.Add(time.Minute)}
	require.NoError(t, db.InsertEscalation(ctx, e1))
	e2 := &Escalation{NotificationID: "n-trace", DedupKey: "trace-k", DueAt: now.Add(-time.Minute)}
	require.NoError(t, db.InsertEscalation(ctx, e2))
	require.NoError(t, db.MarkEscalationFired(ctx, e2.ID))

	escs, err := db.ListEscalationsForNotification(ctx, "n-trace")
	require.NoError(t, err)
	require.Len(t, escs, 2)
	assert.False(t, escs[0].Fired)
	assert.True(t, escs[1].Fired, "fired flag round-trips")
	assert.False(t, escs[0].Cancelled)
	assert.Equal(t, e1.DueAt.UnixMilli(), escs[0].DueAt.UnixMilli())

	// 无关通知 → 空列表而非错误
	empty, err := db.ListNotificationRecipients(ctx, "n-none")
	require.NoError(t, err)
	assert.Empty(t, empty)
	emptyEsc, err := db.ListEscalationsForNotification(ctx, "n-none")
	require.NoError(t, err)
	assert.Empty(t, emptyEsc)
}

// TestNotificationsForSubscriptionHistory 覆盖按订阅人反查通知历史（个人视图）。
func TestNotificationsForSubscriptionHistory(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now()

	s := &Subscription{Name: "个人订阅", Channel: "ntfy", Enabled: true}
	require.NoError(t, db.InsertSubscription(ctx, s))
	for _, id := range []string{"n-h1", "n-h2"} {
		seedNotification(t, db, id, "hist-k", bellapi.SeverityWarning, 0, base)
	}
	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-h1", SubscriptionID: s.ID, Outcome: RecipientSent,
		CreatedAt: base,
	}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-h2", SubscriptionID: s.ID, Outcome: RecipientHeld,
		CreatedAt: base.Add(time.Minute),
	}))

	newest, err := db.NotificationsForSubscription(ctx, s.ID, 1)
	require.NoError(t, err)
	require.Len(t, newest, 1)
	assert.Equal(t, "n-h2", newest[0], "newest first (created_at DESC)")

	all, err := db.NotificationsForSubscription(ctx, s.ID, 0)
	require.NoError(t, err, "limit<=0 falls back to the default page size")
	require.Len(t, all, 2)
	assert.Equal(t, []string{"n-h2", "n-h1"}, all)

	none, err := db.NotificationsForSubscription(ctx, 424242, 5)
	require.NoError(t, err, "unknown subscription answers an empty list, not an error")
	assert.Empty(t, none)
}

// TestFeedbackLedgerAndLastFiringPair 覆盖通知反馈列表与恢复配对查询。
func TestFeedbackLedgerAndLastFiringPair(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	seedNotification(t, db, "n-fp", "fp-k", bellapi.SeverityCritical, 42, now)
	require.NoError(t, db.InsertFeedback(ctx, "n-fp", "confirm", "alice"))
	require.NoError(t, db.InsertFeedback(ctx, "n-fp", "ack", "bob"))

	feedback, err := db.ListFeedback(ctx, "n-fp")
	require.NoError(t, err)
	require.Len(t, feedback, 2)
	assert.Equal(t, "confirm", feedback[0].Action)
	assert.Equal(t, "alice", feedback[0].Actor)
	assert.Equal(t, "n-fp", feedback[0].NotificationID)
	assert.False(t, feedback[0].CreatedAt.IsZero())
	assert.Equal(t, "ack", feedback[1].Action, "ordered by id")

	none, err := db.ListFeedback(ctx, "n-none")
	require.NoError(t, err)
	assert.Empty(t, none)

	// 恢复配对：按 dedup_key 找到最新的 firing 通知及其规则与原始事件严重级
	pair, err := db.LastFiringPair(ctx, "fp-k")
	require.NoError(t, err)
	require.NotNil(t, pair)
	assert.Equal(t, "n-fp", pair.NotificationID)
	assert.Equal(t, int64(42), pair.RuleID)
	assert.Equal(t, bellapi.SeverityCritical, pair.Severity)

	never, err := db.LastFiringPair(ctx, "never-notified")
	require.NoError(t, err)
	assert.Nil(t, never, "unknown key answers nil,nil for the recovery gate")
}

// TestUpdateRecipientOutcomeSettlesQueued 覆盖台账回执：仅 queued/delivered
// 行可被结算，guard 参数与不存在的行都是安静无操作。
func TestUpdateRecipientOutcomeSettlesQueued(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	seedNotification(t, db, "n-ro", "ro-k", bellapi.SeverityError, 0, now)
	s := &Subscription{Name: "回执订阅", Channel: "ntfy", Enabled: true}
	require.NoError(t, db.InsertSubscription(ctx, s))
	other := &Subscription{Name: "旁路订阅", Channel: "smtp", Enabled: true}
	require.NoError(t, db.InsertSubscription(ctx, other))

	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-ro", SubscriptionID: s.ID, Outcome: RecipientQueued, CreatedAt: now,
	}))
	require.NoError(t, db.InsertRecipient(ctx, Recipient{
		NotificationID: "n-ro", SubscriptionID: other.ID, Outcome: RecipientHeld, CreatedAt: now,
	}))

	// guard：任何参数为空直接放行，不碰数据库
	assert.NoError(t, db.UpdateRecipientOutcome(ctx, "", 0, ""))
	// 正常结算 queued → sent
	require.NoError(t, db.UpdateRecipientOutcome(ctx, "n-ro", s.ID, RecipientSent))
	// 不存在的行：no-op
	require.NoError(t, db.UpdateRecipientOutcome(ctx, "n-ghost", s.ID, RecipientSent))

	rows, err := db.ListNotificationRecipients(ctx, "n-ro")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	bySub := map[int64]string{}
	for _, r := range rows {
		bySub[r.SubscriptionID] = r.Outcome
	}
	assert.Equal(t, RecipientSent, bySub[s.ID], "queued row settled by dispatcher result")
	assert.Equal(t, RecipientHeld, bySub[other.ID], "held rows are never touched by the settlement UPDATE")
}

// TestDigestStateRoundtrip 覆盖每日摘要状态键的读写与当日重写（ON CONFLICT）。
func TestDigestStateRoundtrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	day, err := db.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Empty(t, day, "no digest recorded yet → empty day, not an error")

	require.NoError(t, db.MarkDigestSent(ctx, "2026-12-31", 1000))
	day, err = db.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-31", day)

	require.NoError(t, db.MarkDigestSent(ctx, "2027-01-01", 2000), "same key upserts, never duplicates")
	day, err = db.GetDigestLastDay(ctx)
	require.NoError(t, err)
	assert.Equal(t, "2027-01-01", day)
}

// TestLatestDedupCountAndSourceStats 覆盖去重计数读取与站点卡数据源活跃度。
func TestLatestDedupCountAndSourceStats(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "e-d1", Source: "ss-nvr", Type: "t", Severity: "info", Title: "t",
		DedupKey: "dup-k", DedupCount: 2, FiredAt: now, CreatedAt: now.Add(-2 * time.Hour),
	}))
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "e-d2", Source: "ss-nvr", Type: "t", Severity: "info", Title: "t",
		DedupKey: "dup-k", DedupCount: 5, FiredAt: now, CreatedAt: now,
	}))
	require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
		ID: "e-old", Source: "ss-nvr", Type: "t", Severity: "info", Title: "t",
		DedupKey: "dup-old", FiredAt: now, CreatedAt: now.Add(-48 * time.Hour),
	}))

	n, err := db.LatestEventDedupCount(ctx, "dup-k")
	require.NoError(t, err)
	assert.Equal(t, 5, n, "MAX over the key's stored events")
	n, err = db.LatestEventDedupCount(ctx, "no-such-key")
	require.NoError(t, err)
	assert.Equal(t, 0, n, "unknown key → 0")

	last, count := db.SourceStats(ctx, "ss-nvr")
	assert.Equal(t, now.UnixMilli(), last, "newest created_at wins")
	assert.Equal(t, int64(2), count, "both 2h-fresh events are inside the 24h window; the 48h-old one is not")

	last, count = db.SourceStats(ctx, "ghost-src")
	assert.Equal(t, int64(0), last, "unknown source → 0/0")
	assert.Equal(t, int64(0), count)
}

// TestChannelEffectiveMode 覆盖模式归一化：未知/空一律按 broadcast。
func TestChannelEffectiveMode(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"", ChannelModeBroadcast},
		{ChannelModeBroadcast, ChannelModeBroadcast},
		{ChannelModeTemplate, ChannelModeTemplate},
		{"carrier-pigeon", ChannelModeBroadcast},
	} {
		got := Channel{Mode: tc.mode}.EffectiveMode()
		assert.Equal(t, tc.want, got, "mode %q", tc.mode)
	}
}

// TestMailQuotaAdaptersAndMonthBucket 覆盖 bellapi.QuotaLimiter 桥接适配器
// 与月度日历桶（quotaPeriod 的 month 分支此前从未走到）。
func TestMailQuotaAdaptersAndMonthBucket(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 15, 14, 30, 0, 0, time.Local)

	ok, err := db.MailAllow("m:0", "month", 1, now)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = db.MailAllow("m:0", "month", 1, now)
	require.NoError(t, err)
	assert.False(t, ok, "calendar month bucket denies the second send")

	// 桥接适配器与 Mail 前缀方法等价
	ok, err = db.Allow("ad:0", "hour", 0, now)
	require.NoError(t, err)
	assert.True(t, ok, "limit<=0 = unlimited")
	require.NoError(t, db.Stamp("ad:0", now))
	st, err := db.LastStamp("ad:0")
	require.NoError(t, err)
	assert.Equal(t, now.Unix(), st.Unix(), "stamp round-trips at second precision")
	st, err = db.LastStamp("ad:none")
	require.NoError(t, err)
	assert.True(t, st.IsZero(), "unknown key → zero time")
	require.NoError(t, db.Refund("ad:0", "hour", now))
}

// TestHeartbeatBeatAge 覆盖看板用的 last-beat 年龄换算。
func TestHeartbeatBeatAge(t *testing.T) {
	now := time.Now()
	assert.Equal(t, int64(-1), HeartbeatWatch{}.BeatAge(now), "never beat → -1")
	w := HeartbeatWatch{LastBeatMS: now.Add(-90 * time.Second).UnixMilli()}
	assert.Equal(t, int64(90), w.BeatAge(now))
}

// TestRuleLastTriggeredUnsetAndInsertDefaults 覆盖冷却锚点的三种读取路径
// 与 InsertRule 的显式值/默认值分流。
func TestRuleLastTriggeredUnsetAndInsertDefaults(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	explicit := &rule.Rule{
		Name: "显式参数", Match: rule.Match{Source: "nvr"}, Enabled: true,
		CooldownSeconds: 123, DedupSeconds: 45, PersistFilter: 2, Priority: 7,
	}
	require.NoError(t, db.InsertRule(ctx, explicit))
	got, err := db.GetRule(ctx, explicit.ID)
	require.NoError(t, err)
	assert.Equal(t, 123, got.CooldownSeconds, "non-zero values are kept, not defaulted")
	assert.Equal(t, 7, got.Priority)

	def := &rule.Rule{Name: "默认参数", Match: rule.Match{Type: "health"}}
	require.NoError(t, db.InsertRule(ctx, def))
	got, err = db.GetRule(ctx, def.ID)
	require.NoError(t, err)
	assert.Equal(t, 300, got.CooldownSeconds, "zero cooldown → default 300")
	assert.Equal(t, 60, got.DedupSeconds)
	assert.Equal(t, 100, got.Priority)

	// 从未触发：last_triggered_at 为 NULL → 零时间而非错误
	ts, err := db.RuleLastTriggered(ctx, explicit.ID)
	require.NoError(t, err)
	assert.True(t, ts.IsZero(), "NULL anchor reads as zero time")

	// 不存在的规则：同样安静地返回零时间（调用方按“从未触发”处理）
	ts, err = db.RuleLastTriggered(ctx, 987654)
	require.NoError(t, err)
	assert.True(t, ts.IsZero())
}

// TestListEventsMoreFilters 覆盖 ListEvents 的 Until / Type / Severity 过滤分支
// （Since / Source / Limit / DedupKey 已由既有用例覆盖）。
func TestListEventsMoreFilters(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	t0 := time.Now().Add(-2 * time.Hour)
	t1 := time.Now().Add(-1 * time.Hour)
	t2 := time.Now()

	mk := func(id, source, typ, sev string, at time.Time) {
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: id, Source: source, Type: typ, Severity: sev, Title: "e",
			DedupKey: "k", FiredAt: at, CreatedAt: at,
		}))
	}
	mk("e-0", "nvr", "motion", bellapi.SeverityWarning, t0)
	mk("e-1", "nvr", "health", bellapi.SeverityCritical, t1)
	mk("e-2", "zbx", "motion", bellapi.SeverityInfo, t2)

	until, err := db.ListEvents(ctx, EventFilter{Until: t2.UnixMilli()})
	require.NoError(t, err)
	require.Len(t, until, 2, "created_at < Until excludes the newest")
	assert.Equal(t, "e-1", until[0].ID)

	byType, err := db.ListEvents(ctx, EventFilter{Type: "motion"})
	require.NoError(t, err)
	require.Len(t, byType, 2)
	assert.Equal(t, "e-2", byType[0].ID)

	bySev, err := db.ListEvents(ctx, EventFilter{Severity: bellapi.SeverityCritical})
	require.NoError(t, err)
	require.Len(t, bySev, 1)
	assert.Equal(t, "e-1", bySev[0].ID)

	combined, err := db.ListEvents(ctx, EventFilter{Source: "nvr", Type: "motion"})
	require.NoError(t, err)
	require.Len(t, combined, 1, "filters AND together")
	assert.Equal(t, "e-0", combined[0].ID)
}

// TestListNotificationsMoreFilters 覆盖 ListNotifications 的 Before / Severity /
// UnreadOnly 过滤分支（Since 由既有用例覆盖）。
func TestListNotificationsMoreFilters(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	t0 := time.Now().Add(-2 * time.Hour)
	t1 := time.Now().Add(-1 * time.Hour)
	t2 := time.Now()

	seedNotification(t, db, "n-f0", "k0", bellapi.SeverityWarning, 0, t0)
	seedNotification(t, db, "n-f1", "k1", bellapi.SeverityCritical, 0, t1)
	seedNotification(t, db, "n-f2", "k2", bellapi.SeverityWarning, 0, t2)
	require.NoError(t, db.MarkNotificationRead(ctx, "n-f0"))

	before, err := db.ListNotifications(ctx, NotificationFilter{Before: t2.UnixMilli()})
	require.NoError(t, err)
	require.Len(t, before, 2, "created_at < Before excludes the newest")
	assert.Equal(t, "n-f1", before[0].ID, "newest first inside the window")

	bySev, err := db.ListNotifications(ctx, NotificationFilter{Severity: bellapi.SeverityWarning})
	require.NoError(t, err)
	require.Len(t, bySev, 2)

	unread, err := db.ListNotifications(ctx, NotificationFilter{UnreadOnly: true})
	require.NoError(t, err)
	require.Len(t, unread, 2, "read notification filtered out")
	for _, n := range unread {
		assert.NotEqual(t, "n-f0", n.ID)
	}

	all, err := db.ListNotifications(ctx, NotificationFilter{})
	require.NoError(t, err)
	assert.Len(t, all, 3)
}

// TestGetIngestTokenByValueAndCount 覆盖心跳心跳路径按 token 值反查凭据、
// 计数种子检查与 missed_n 归一化。
func TestGetIngestTokenByValueAndCount(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	tok := &IngestToken{
		Name: "nvr", Token: "tok-abc123", DefaultSource: "nvr", BotSecret: "bs",
		Protocols:          []string{"webhook", "alertmanager"},
		HeartbeatTimeoutS:  60,
		HeartbeatSchedule:  "interval:30s",
		HeartbeatTimezone:  "Asia/Shanghai",
		HeartbeatGraceS:    120,
		HeartbeatSourceRef: "cam-1",
		HeartbeatMissedN:   3,
	}
	require.NoError(t, db.InsertIngestToken(ctx, tok))

	got, err := db.GetIngestTokenByValue(ctx, "tok-abc123")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "nvr", got.Name)
	assert.Equal(t, "nvr", got.DefaultSource)
	assert.Equal(t, "bs", got.BotSecret)
	assert.Equal(t, []string{"webhook", "alertmanager"}, got.Protocols, "protocol set round-trips")
	assert.Equal(t, 60, got.HeartbeatTimeoutS)
	assert.Equal(t, "interval:30s", got.HeartbeatSchedule)
	assert.Equal(t, 3, got.HeartbeatMissedN, "explicit missed_n kept")
	assert.False(t, got.CreatedAt.IsZero())

	_, err = db.GetIngestTokenByValue(ctx, "tok-nope")
	require.Error(t, err, "unknown token value is an error for the beat path")

	n, err := db.CountIngestTokens(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
}

// TestGetHeartbeatWatchNilAndFilled 覆盖单 token 看视查询：未知 token 返回
// nil,nil（看门狗跳过），正常 token 返回 COALESCE 出的默认状态。
func TestGetHeartbeatWatchNilAndFilled(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	w, err := db.GetHeartbeatWatch(ctx, 1)
	require.NoError(t, err)
	assert.Nil(t, w, "no tokens at all → nil watch, no error")

	tok := &IngestToken{
		Name: "看门狗", Token: "tok-watch1", DefaultSource: "nvr",
		HeartbeatTimeoutS:  30,
		HeartbeatTimezone:  "Asia/Shanghai",
		HeartbeatGraceS:    60,
		HeartbeatSourceRef: "cam-9",
		HeartbeatMissedN:   2,
	}
	require.NoError(t, db.InsertIngestToken(ctx, tok))

	w, err = db.GetHeartbeatWatch(ctx, tok.ID)
	require.NoError(t, err)
	require.NotNil(t, w)
	assert.Equal(t, tok.ID, w.TokenID)
	assert.Equal(t, "nvr", w.Source)
	assert.Equal(t, "看门狗", w.Name)
	assert.Equal(t, 30, w.TimeoutS)
	assert.Equal(t, "Asia/Shanghai", w.Timezone)
	assert.Equal(t, 60, w.GraceS)
	assert.Equal(t, "cam-9", w.SourceRef)
	assert.Equal(t, 2, w.MissedN)
	assert.Equal(t, int64(0), w.LastBeatMS, "never beat → no baseline")
	assert.Equal(t, HeartbeatOK, w.State, "missing state row COALESCEs to ok")
	assert.Equal(t, int64(0), w.AlertedAtMS)

	// 触发一次心跳后基线出现
	recovered, err := db.TouchHeartbeat(ctx, tok.ID)
	require.NoError(t, err)
	assert.False(t, recovered, "first beat is not a recovery")
	w, err = db.GetHeartbeatWatch(ctx, tok.ID)
	require.NoError(t, err)
	require.NotNil(t, w)
	assert.Greater(t, w.LastBeatMS, int64(0))
}

// TestEncryptChannelSecretsEdgeCases 覆盖加密迁移的两个边界：未配置 cipher
// 时快速失败；遗留非 JSON 行原样跳过、不报错。
func TestEncryptChannelSecretsEdgeCases(t *testing.T) {
	ctx := context.Background()

	plain := openTestDB(t) // 未安装 cipher
	_, _, err := plain.EncryptChannelSecrets(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cipher not configured")

	db := openTestDB(t)
	db.SetCrypto(cipher(t))
	mustExecRaw(t, db, `INSERT INTO channels (name, type, config_json, enabled, created_at, updated_at)
		 VALUES ('legacy', 'generic', 'not-json-at-all', 1, 0, 0)`)

	chans, fields, err := db.EncryptChannelSecrets(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, chans, "legacy non-JSON row left untouched")
	assert.Equal(t, 0, fields)
}

// TestBackfillSkipsExplicitModes 覆盖频道模式回填的跳过分支：
// 已有显式 mode 的行不再被重分类。
func TestBackfillSkipsExplicitModes(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	c := &Channel{Name: "模板频道", Type: "webhook", ConfigJSON: "{}",
		Enabled: true, Mode: ChannelModeTemplate}
	require.NoError(t, db.InsertChannel(ctx, c))

	require.NoError(t, db.backfillChannelModes(ctx), "explicit modes are skipped, nothing rewritten")
	got, err := db.GetChannel(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, ChannelModeTemplate, got.Mode)
}

// TestInhibitionInsertDefaultsAndAuditLimit 覆盖抑制规则缺省过期窗口与
// 审计列表的默认分页。
func TestInhibitionInsertDefaultsAndAuditLimit(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	r := &InhibitionRule{
		Name:          "摄像头联动",
		SourceMatch:   rule.Match{Source: "nvr"},
		TriggersOn:    rule.Match{Type: "motion"},
		SuppressMatch: rule.Match{Type: "motion"},
		Enabled:       true,
	}
	require.NoError(t, db.InsertInhibitionRule(ctx, r))
	got, err := db.GetInhibitionRule(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, 3600, got.ExpiresAfterS, "non-positive expires_after_s → default 3600")

	audit, err := db.ListInhibitionAudit(ctx, 0)
	require.NoError(t, err, "limit<=0 falls back to the default page")
	assert.Empty(t, audit)
}

// TestMuteIntervalLookupsEdgeCases 覆盖静默时间窗的缺失 id 删除/更新语义
// 与按名解析。
func TestMuteIntervalLookupsEdgeCases(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	m := &MuteInterval{Name: "夜间", CronExpr: "22:00-07:00", Timezone: "Asia/Shanghai"}
	require.NoError(t, db.InsertMuteInterval(ctx, m))

	found, err := db.FindMuteIntervalByName(ctx, "夜间")
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, m.ID, found.ID)
	assert.Equal(t, []string{}, found.Exceptions, "nil exceptions stored as an empty set")

	none, err := db.FindMuteIntervalByName(ctx, "午休")
	require.NoError(t, err)
	assert.Nil(t, none, "unknown name → nil, nil")

	um := &MuteInterval{ID: 987654, Name: "幽灵"}
	assert.ErrorIs(t, db.UpdateMuteInterval(ctx, um), sql.ErrNoRows, "update missing → ErrNoRows")
	assert.ErrorIs(t, db.DeleteMuteInterval(ctx, 987654), sql.ErrNoRows, "delete missing → ErrNoRows")
}
