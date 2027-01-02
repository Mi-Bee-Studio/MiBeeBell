package store

// 覆盖率补强测试第二部分（2027-01-02）：
//  1. 损坏行注入 —— 直接写 SQL 造出损坏 JSON / 类型错位的行，验证扫描层
//     把坏数据变成显式错误而不是 panic 或静默错值；
//  2. 关闭连接容错 —— Migrate 后 Close，逐个调用全部仓储方法，断言都返回
//     错误而非 panic（连接层失败必须优雅落地）。
//
// 两类用例都不依赖任何方言特性（ADR-026），仅用 SQL 标准类型行为。

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustExecRaw 绕过仓储层直接执行一条 SQL（造损坏行专用）。
func mustExecRaw(t *testing.T, db *DB, query string) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), query)
	require.NoError(t, err)
}

// corruptDB 返回一个已迁移完成、可被 raw SQL 注入坏行的干净库。
func corruptDB(t *testing.T) *DB {
	t.Helper()
	return openTestDB(t)
}

// TestCorruptJSONRowsFailLoud：损坏的 JSON 列必须让扫描层显式报错，
// 或按“空集”语义降级（protocols / exceptions 的 fail-closed 约定）。
func TestCorruptJSONRowsFailLoud(t *testing.T) {
	ctx := context.Background()

	t.Run("rule match_json", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO rules (name, match_json, channels, escalate_after_seconds, created_at, updated_at)
			VALUES ('badmatch', 'NOTJSON', '[]', 0, 0, 0)`)
		_, err := db.ListRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "match_json")
	})

	t.Run("rule channels", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO rules (name, match_json, channels, escalate_after_seconds, created_at, updated_at)
			VALUES ('badchan', '{}', 'NOTJSON', 0, 0, 0)`)
		_, err := db.ListRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "channels")
	})

	t.Run("rule escalate_to", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO rules (name, match_json, channels, escalate_after_seconds, escalate_to, created_at, updated_at)
			VALUES ('badesk', '{}', '[]', 0, 'NOTJSON', 0, 0)`)
		_, err := db.ListRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escalate_to")
	})

	t.Run("subscription match_json", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO subscriptions
			(name, match_json, channel, overrides_json, enabled, created_at, updated_at)
			VALUES ('badmatch', 'NOTJSON', '', '{}', 1, 0, 0)`)
		_, err := db.ListSubscriptions(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "match_json")
	})

	t.Run("subscription overrides_json", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO subscriptions
			(name, match_json, channel, overrides_json, enabled, created_at, updated_at)
			VALUES ('badov', '{}', '', 'NOTJSON', 1, 0, 0)`)
		_, err := db.ListSubscriptions(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "overrides_json")
	})

	t.Run("subscription undecryptable overrides", func(t *testing.T) {
		db := corruptDB(t)
		db.SetCrypto(cipher(t)) // 密文不是本 cipher 加的 → 解密必须炸出来
		mustExecRaw(t, db, `INSERT INTO subscriptions
			(name, match_json, channel, overrides_json, enabled, created_at, updated_at)
			VALUES ('badenc', '{}', '', '{"token":"enc:garbage-not-a-ciphertext"}', 1, 0, 0)`)
		_, err := db.ListSubscriptions(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "overrides")
	})

	t.Run("silence match_json", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO silences (match_json, starts_at, ends_at, created_at)
			VALUES ('NOTJSON', 0, 0, 0)`)
		_, err := db.ListSilences(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "match_json")
	})

	t.Run("inhibition source_match", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO inhibition_rules
			(name, source_match_json, triggers_on_json, suppress_match_json, created_at, updated_at)
			VALUES ('badsrc', 'NOTJSON', '{}', '{}', 0, 0)`)
		_, err := db.ListInhibitionRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "source_match")
	})

	t.Run("inhibition triggers_on", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO inhibition_rules
			(name, source_match_json, triggers_on_json, suppress_match_json, created_at, updated_at)
			VALUES ('badtrg', '{}', 'NOTJSON', '{}', 0, 0)`)
		_, err := db.ListInhibitionRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "triggers_on")
	})

	t.Run("inhibition suppress_match", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO inhibition_rules
			(name, source_match_json, triggers_on_json, suppress_match_json, created_at, updated_at)
			VALUES ('badsup', '{}', '{}', 'NOTJSON', 0, 0)`)
		_, err := db.ListInhibitionRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "suppress_match")
	})

	t.Run("ingest token protocols fail closed", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO ingest_tokens (name, token, created_at, updated_at, protocols)
			VALUES ('p-empty', 'tok-px1', 0, 0, '')`)
		mustExecRaw(t, db, `INSERT INTO ingest_tokens (name, token, created_at, updated_at, protocols)
			VALUES ('p-corrupt', 'tok-px2', 0, 0, 'NOTJSON')`)
		toks, err := db.ListIngestTokens(ctx)
		require.NoError(t, err, "corrupt protocol set must NOT error the listing")
		require.Len(t, toks, 2)
		assert.Nil(t, toks[0].Protocols, "empty column → nil set (accepts nothing)")
		assert.Nil(t, toks[1].Protocols, "corrupt column → nil set (accepts nothing)")
	})

	t.Run("mute interval null exceptions", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO mute_intervals (name, cron_expr, exceptions_json, created_at, updated_at)
			VALUES ('m1', '', 'null', 0, 0)`)
		got, err := db.ListMuteIntervals(ctx)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, []string{}, got[0].Exceptions, "null JSON degrades to an empty exception set")
	})
}

// TestCorruptTypedRowsFailScan：把整型列写成文本制造类型错位，
// 扫描层必须显式报错（NOT JSON，纯 driver 层转换失败）。
func TestCorruptTypedRowsFailScan(t *testing.T) {
	ctx := context.Background()

	seedEventNotif := func(t *testing.T, db *DB, evID, nID string) {
		t.Helper()
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{
			ID: evID, Source: "s", Type: "t", Severity: "info", Title: "t",
			DedupKey: "k", FiredAt: time.Now(),
		}))
		require.NoError(t, db.InsertNotification(ctx, &Notification{
			ID: nID, EventID: evID, Severity: "info", Title: "t",
		}))
	}

	t.Run("events", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO events (id, source, type, severity, title, dedup_key, fired_at, created_at)
			VALUES ('e-bad', 's', 't', 'info', 't', 'k', 0, 'boom')`)
		_, err := db.ListEvents(ctx, EventFilter{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan event")
	})

	t.Run("deliveries", func(t *testing.T) {
		db := corruptDB(t)
		seedEventNotif(t, db, "e1", "n1")
		mustExecRaw(t, db, `INSERT INTO deliveries (notification_id, channel_name, status, created_at, updated_at)
			VALUES ('n1', 'c', 'sent', 'boom', 0)`)
		_, err := db.ListDeliveries(ctx, "n1", 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan delivery")
	})

	t.Run("trace recipients", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO notification_recipients (notification_id, subscription_id, outcome, created_at)
			VALUES ('n-any', 1, 'queued', 'boom')`)
		_, err := db.ListNotificationRecipients(ctx, "n-any")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan notification recipient")
	})

	t.Run("trace escalations", func(t *testing.T) {
		db := corruptDB(t)
		seedEventNotif(t, db, "e1", "n1")
		mustExecRaw(t, db, `INSERT INTO escalations (notification_id, dedup_key, due_at, created_at)
			VALUES ('n1', 'k', 'boom', 0)`)
		_, err := db.ListEscalationsForNotification(ctx, "n1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan escalation")
	})

	t.Run("ingest tokens", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO ingest_tokens (name, token, created_at, updated_at)
			VALUES ('bad', 'tok-bad', 'boom', 0)`)
		_, err := db.ListIngestTokens(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan ingest token")
	})

	t.Run("rules", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO rules (name, match_json, channels, priority, escalate_after_seconds, created_at, updated_at)
			VALUES ('bads', '{}', '[]', 'boom', 0, 0, 0)`)
		_, err := db.ListRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan rule")
	})

	t.Run("channels", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO channels (name, type, config_json, enabled, created_at, updated_at)
			VALUES ('badc', 'generic', '{}', 'boom', 0, 0)`)
		_, err := db.ListChannels(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan channel")
	})

	t.Run("notifications list", func(t *testing.T) {
		db := corruptDB(t)
		seedEventNotif(t, db, "e1", "n-ok")
		mustExecRaw(t, db, `INSERT INTO notifications (id, event_id, severity, title, body, created_at)
			VALUES ('n-bad', 'e1', 'info', 't', '', 'boom')`)
		_, err := db.ListNotifications(ctx, NotificationFilter{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan notification")
	})

	t.Run("flow stats", func(t *testing.T) {
		db := corruptDB(t)
		seedEventNotif(t, db, "e1", "n-ok")
		mustExecRaw(t, db, `INSERT INTO notifications (id, event_id, rule_id, severity, title, body, created_at)
			VALUES ('n-bad', 'e1', 1, 'info', 't', '', 'boom')`)
		_, err := db.FlowStats(ctx, 0, time.Now().UnixMilli())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "flow")
	})

	t.Run("heartbeat monitored", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO ingest_tokens (name, token, created_at, updated_at, heartbeat_timeout_s)
			VALUES ('badhb', 'tok-hb', 0, 0, 'boom')`)
		_, err := db.ListHeartbeatMonitored(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan heartbeat watch")
	})

	t.Run("subscriptions", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO subscriptions
			(name, match_json, channel, overrides_json, enabled, created_at, updated_at)
			VALUES ('bads', '{}', '', '{}', 1, 'boom', 0)`)
		_, err := db.ListSubscriptions(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan subscription")
	})

	t.Run("held recipients join", func(t *testing.T) {
		db := corruptDB(t)
		seedEventNotif(t, db, "e1", "n1")
		mustExecRaw(t, db, `UPDATE notifications SET created_at = 'boom' WHERE id = 'n1'`)
		mustExecRaw(t, db, `INSERT INTO notification_recipients (notification_id, subscription_id, outcome, created_at)
			VALUES ('n1', 5, 'held', 0)`)
		_, err := db.HeldRecipients(ctx, 5)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan held recipient")
	})

	t.Run("silences", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO silences (match_json, starts_at, ends_at, created_at)
			VALUES ('{}', 'boom', 0, 0)`)
		_, err := db.ListSilences(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan silence")
	})

	t.Run("inhibition rules", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO inhibition_rules
			(name, source_match_json, triggers_on_json, suppress_match_json, expires_after_s, enabled, created_at, updated_at)
			VALUES ('badi', '{}', '{}', '{}', 'boom', 1, 0, 0)`)
		_, err := db.ListInhibitionRules(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan inhibition rule")
	})

	t.Run("inhibition audit", func(t *testing.T) {
		db := corruptDB(t)
		mustExecRaw(t, db, `INSERT INTO inhibition_audit
			(rule_id, rule_name, source, trigger_dedup_key, suppressed_event_id, suppressed_dedup_key, reason, created_at)
			VALUES (1, 'r', 's', 'k', 'e', 'dk', 'r', 'boom')`)
		_, err := db.ListInhibitionAudit(ctx, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan inhibition audit")
	})
}

// TestClosedDBEveryRepoMethodFailsGracefully：关闭连接后每个仓储方法都必须
// 返回错误且不 panic —— 连接层故障永远以错误形态落地，绝不允许静默成功。
func TestClosedDBEveryRepoMethodFailsGracefully(t *testing.T) {
	ctx := context.Background()
	db, err := Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "closed-lift.db")})
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx))
	db.SetCrypto(cipher(t)) // 让 EncryptChannelSecrets 走到查询这一步
	require.NoError(t, db.Close())

	now := time.Now()
	cases := []struct {
		name string
		fn   func(*DB) error
	}{
		{"ListRules", func(d *DB) error { _, e := d.ListRules(ctx); return e }},
		{"InsertRule", func(d *DB) error { return d.InsertRule(ctx, &rule.Rule{Name: "x"}) }},
		{"UpdateRule", func(d *DB) error { return d.UpdateRule(ctx, &rule.Rule{ID: 1}) }},
		{"DeleteRule", func(d *DB) error { return d.DeleteRule(ctx, 1) }},
		{"UpdateRuleLastTriggered", func(d *DB) error { return d.UpdateRuleLastTriggered(ctx, 1, now) }},
		{"RuleLastTriggered", func(d *DB) error { _, e := d.RuleLastTriggered(ctx, 1); return e }},
		{"ListChannels", func(d *DB) error { _, e := d.ListChannels(ctx); return e }},
		{"GetChannel", func(d *DB) error { _, e := d.GetChannel(ctx, 1); return e }},
		{"UpdateChannel", func(d *DB) error { return d.UpdateChannel(ctx, &Channel{ID: 1}) }},
		{"DeleteChannel", func(d *DB) error { return d.DeleteChannel(ctx, 1) }},
		{"InsertChannel", func(d *DB) error { return d.InsertChannel(ctx, &Channel{Name: "c"}) }},
		{"ListEnabledChannels", func(d *DB) error { _, e := d.ListEnabledChannels(ctx); return e }},
		{"InsertFeedback", func(d *DB) error { return d.InsertFeedback(ctx, "n", "ack", "a") }},
		{"DeleteNotificationsOlderThan", func(d *DB) error { _, e := d.DeleteNotificationsOlderThan(ctx, 0); return e }},
		{"DeleteDeliveriesOlderThan", func(d *DB) error { _, e := d.DeleteDeliveriesOlderThan(ctx, 0); return e }},
		{"PurgeStaleSources", func(d *DB) error { _, e := d.PurgeStaleSources(ctx, nil, 0); return e }},
		{"ListSilences", func(d *DB) error { _, e := d.ListSilences(ctx); return e }},
		{"InsertSilence", func(d *DB) error { return d.InsertSilence(ctx, &Silence{}) }},
		{"DeleteSilence", func(d *DB) error { return d.DeleteSilence(ctx, 1) }},
		{"InsertNotification", func(d *DB) error {
			return d.InsertNotification(ctx, &Notification{ID: "n1", EventID: "e1", Severity: "info", Title: "t"})
		}},
		{"ListNotifications", func(d *DB) error { _, e := d.ListNotifications(ctx, NotificationFilter{}); return e }},
		{"MarkNotificationEscalated", func(d *DB) error { return d.MarkNotificationEscalated(ctx, "n1", "critical") }},
		{"InsertEscalation", func(d *DB) error {
			return d.InsertEscalation(ctx, &Escalation{NotificationID: "n1", DedupKey: "k", DueAt: now})
		}},
		{"DueEscalations", func(d *DB) error { _, e := d.DueEscalations(ctx, now, 10); return e }},
		{"MarkEscalationFired", func(d *DB) error { return d.MarkEscalationFired(ctx, 1) }},
		{"CancelEscalationsByKey", func(d *DB) error { _, e := d.CancelEscalationsByKey(ctx, "k"); return e }},
		{"UpdateEventDedupCount", func(d *DB) error { return d.UpdateEventDedupCount(ctx, "k", 2) }},
		{"LatestEventDedupCount", func(d *DB) error { _, e := d.LatestEventDedupCount(ctx, "k"); return e }},
		{"InsertEvent", func(d *DB) error {
			return d.InsertEvent(ctx, &bellapi.Event{
				ID: "e-x", Source: "s", Type: "t", Severity: "info", Title: "t", DedupKey: "k", FiredAt: now,
			})
		}},
		{"DeleteEventsOlderThan", func(d *DB) error { _, e := d.DeleteEventsOlderThan(ctx, 0); return e }},
		{"ListNotificationRecipients", func(d *DB) error { _, e := d.ListNotificationRecipients(ctx, "n"); return e }},
		{"ListEscalationsForNotification", func(d *DB) error { _, e := d.ListEscalationsForNotification(ctx, "n"); return e }},
		{"MarkNotificationRead", func(d *DB) error { return d.MarkNotificationRead(ctx, "n") }},
		{"LastFiringPair", func(d *DB) error { _, e := d.LastFiringPair(ctx, "k"); return e }},
		{"LastFiringEscalated", func(d *DB) error { _, e := d.LastFiringEscalated(ctx, "k"); return e }},
		{"ListFeedback", func(d *DB) error { _, e := d.ListFeedback(ctx, "n"); return e }},
		{"LastNotifiedState", func(d *DB) error { _, e := d.LastNotifiedState(ctx, "k"); return e }},
		{"ListSubscriptions", func(d *DB) error { _, e := d.ListSubscriptions(ctx); return e }},
		{"UpdateSubscription", func(d *DB) error { return d.UpdateSubscription(ctx, &Subscription{ID: 1}) }},
		{"DeleteSubscription", func(d *DB) error { return d.DeleteSubscription(ctx, 1) }},
		{"InsertRecipient", func(d *DB) error {
			return d.InsertRecipient(ctx, Recipient{NotificationID: "n", SubscriptionID: 1, Outcome: RecipientQueued})
		}},
		{"UpdateRecipientOutcome", func(d *DB) error { return d.UpdateRecipientOutcome(ctx, "n", 1, RecipientSent) }},
		{"SubscriptionsWithHeld", func(d *DB) error { _, e := d.SubscriptionsWithHeld(ctx); return e }},
		{"HeldRecipients", func(d *DB) error { _, e := d.HeldRecipients(ctx, 1); return e }},
		{"MarkRecipientsFlushed", func(d *DB) error { return d.MarkRecipientsFlushed(ctx, []int64{1}, now) }},
		{"ListSubscriptionStats", func(d *DB) error { _, e := d.ListSubscriptionStats(ctx, 0); return e }},
		{"LastFiringEvent", func(d *DB) error { _, e := d.LastFiringEvent(ctx, "k"); return e }},
		{"DeleteRecipientsOlderThan", func(d *DB) error { _, e := d.DeleteRecipientsOlderThan(ctx, 0); return e }},
		{"NotificationsForSubscription", func(d *DB) error { _, e := d.NotificationsForSubscription(ctx, 1, 10); return e }},
		{"GetMeta", func(d *DB) error { _, _, e := d.GetMeta(ctx, "k"); return e }},
		{"SetMeta", func(d *DB) error { return d.SetMeta(ctx, "k", "v") }},
		{"ListIngestTokens", func(d *DB) error { _, e := d.ListIngestTokens(ctx); return e }},
		{"InsertIngestToken", func(d *DB) error { return d.InsertIngestToken(ctx, &IngestToken{Name: "t"}) }},
		{"UpdateIngestToken", func(d *DB) error {
			return d.UpdateIngestToken(ctx, 1, "n", "s", "bs", []string{"webhook"}, HeartbeatConfig{})
		}},
		{"GetIngestToken", func(d *DB) error { _, e := d.GetIngestToken(ctx, 1); return e }},
		{"GetIngestTokenByValue", func(d *DB) error { _, e := d.GetIngestTokenByValue(ctx, "v"); return e }},
		{"DeleteIngestToken", func(d *DB) error { return d.DeleteIngestToken(ctx, 1) }},
		{"CountIngestTokens", func(d *DB) error { _, e := d.CountIngestTokens(ctx); return e }},
		{"InsertDelivery", func(d *DB) error { return d.InsertDelivery(ctx, &Delivery{NotificationID: "n"}) }},
		{"ListDeliveries", func(d *DB) error { _, e := d.ListDeliveries(ctx, "n", 10); return e }},
		{"UpdateChannelHealth", func(d *DB) error { return d.UpdateChannelHealth(ctx, "c", "ok") }},
		{"CountChannelSentSince", func(d *DB) error { _, e := d.CountChannelSentSince(ctx, "c", 0); return e }},
		{"ListHeartbeatMonitored", func(d *DB) error { _, e := d.ListHeartbeatMonitored(ctx); return e }},
		{"GetHeartbeatWatch", func(d *DB) error { _, e := d.GetHeartbeatWatch(ctx, 1); return e }},
		{"TouchHeartbeat", func(d *DB) error { _, e := d.TouchHeartbeat(ctx, 1); return e }},
		{"SetHeartbeatState", func(d *DB) error { return d.SetHeartbeatState(ctx, 1, HeartbeatAlerted) }},
		{"deleteHeartbeatState", func(d *DB) error { return d.deleteHeartbeatState(ctx, 1) }},
		{"GetDigestLastDay", func(d *DB) error { _, e := d.GetDigestLastDay(ctx); return e }},
		{"MarkDigestSent", func(d *DB) error { return d.MarkDigestSent(ctx, "2027-01-02", 0) }},
		{"MailAllow", func(d *DB) error { _, e := d.MailAllow("k", "day", 5, now); return e }},
		{"MailRefund", func(d *DB) error { return d.MailRefund("k", "day", now) }},
		{"MailStamp", func(d *DB) error { return d.MailStamp("k", now) }},
		{"MailLastStamp", func(d *DB) error { _, e := d.MailLastStamp("k"); return e }},
		{"Allow", func(d *DB) error { _, e := d.Allow("k", "day", 5, now); return e }},
		{"Refund", func(d *DB) error { return d.Refund("k", "day", now) }},
		{"Stamp", func(d *DB) error { return d.Stamp("k", now) }},
		{"LastStamp", func(d *DB) error { _, e := d.LastStamp("k"); return e }},
		{"Overview", func(d *DB) error { _, e := d.Overview(ctx, 0, 0); return e }},
		{"MarkAllNotificationsRead", func(d *DB) error { _, e := d.MarkAllNotificationsRead(ctx); return e }},
		{"FlowStats", func(d *DB) error { _, e := d.FlowStats(ctx, 0, 0); return e }},
		{"ListInhibitionRules", func(d *DB) error { _, e := d.ListInhibitionRules(ctx); return e }},
		{"GetInhibitionRule", func(d *DB) error { _, e := d.GetInhibitionRule(ctx, 1); return e }},
		{"InsertInhibitionRule", func(d *DB) error { return d.InsertInhibitionRule(ctx, &InhibitionRule{Name: "i"}) }},
		{"UpdateInhibitionRule", func(d *DB) error { return d.UpdateInhibitionRule(ctx, &InhibitionRule{ID: 1}) }},
		{"DeleteInhibitionRule", func(d *DB) error { return d.DeleteInhibitionRule(ctx, 1) }},
		{"UpsertInhibitionState", func(d *DB) error {
			return d.UpsertInhibitionState(ctx, InhibitionState{RuleID: 1, Source: "s"})
		}},
		{"ActiveInhibition", func(d *DB) error { _, e := d.ActiveInhibition(ctx, 1, "s", 0); return e }},
		{"ClearInhibitionByTrigger", func(d *DB) error { return d.ClearInhibitionByTrigger(ctx, "s", "k") }},
		{"InsertInhibitionAudit", func(d *DB) error {
			return d.InsertInhibitionAudit(ctx, InhibitionAudit{RuleID: 1, Source: "s", TriggerDedupKey: "k", SuppressedEventID: "e"})
		}},
		{"ListInhibitionAudit", func(d *DB) error { _, e := d.ListInhibitionAudit(ctx, 0); return e }},
		{"ListMuteIntervals", func(d *DB) error { _, e := d.ListMuteIntervals(ctx); return e }},
		{"GetMuteInterval", func(d *DB) error { _, e := d.GetMuteInterval(ctx, 1); return e }},
		{"InsertMuteInterval", func(d *DB) error { return d.InsertMuteInterval(ctx, &MuteInterval{Name: "m"}) }},
		{"UpdateMuteInterval", func(d *DB) error { return d.UpdateMuteInterval(ctx, &MuteInterval{ID: 1}) }},
		{"DeleteMuteInterval", func(d *DB) error { return d.DeleteMuteInterval(ctx, 1) }},
		{"FindMuteIntervalByName", func(d *DB) error { _, e := d.FindMuteIntervalByName(ctx, "m"); return e }},
		{"UpsertClawSession", func(d *DB) error {
			return d.UpsertClawSession(ctx, &ClawSession{AppID: "a", OpenID: "o", ContextToken: "t", QuotaRemaining: 1})
		}},
		{"ConsumeClawSession", func(d *DB) error { _, e := d.ConsumeClawSession(ctx, "a", "o", time.Minute); return e }},
		{"RefundClawSession", func(d *DB) error { return d.RefundClawSession(ctx, "a", "o") }},
		{"DeleteStaleClawSessions", func(d *DB) error { _, e := d.DeleteStaleClawSessions(ctx, time.Hour); return e }},
		{"GetClawCursor", func(d *DB) error { _, e := d.GetClawCursor(ctx, "bot"); return e }},
		{"SetClawCursor", func(d *DB) error { return d.SetClawCursor(ctx, "bot", "buf") }},
		{"UpsertCooldownDeferral", func(d *DB) error {
			return d.UpsertCooldownDeferral(ctx, CooldownDeferral{DedupKey: "k", EventID: "e", RuleID: 1, DueAt: now})
		}},
		{"DueCooldownDeferrals", func(d *DB) error { _, e := d.DueCooldownDeferrals(ctx, now, 10); return e }},
		{"ClaimCooldownDeferral", func(d *DB) error { _, e := d.ClaimCooldownDeferral(ctx, "k", "e"); return e }},
		{"CancelCooldownDeferral", func(d *DB) error { _, e := d.CancelCooldownDeferral(ctx, "k"); return e }},
		{"backfillChannelModes", func(d *DB) error { return d.backfillChannelModes(ctx) }},
		{"EncryptChannelSecrets", func(d *DB) error { _, _, e := d.EncryptChannelSecrets(ctx); return e }},
	}
	for _, tc := range cases {
		assert.Error(t, tc.fn(db), "%s must fail on a closed connection, not panic or lie", tc.name)
	}
}
