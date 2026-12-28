package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ── silences ───────────────────────────────────────────────────────────

// ListSilences returns all silences (caller filters active ones).
func (d *DB) ListSilences(ctx context.Context) ([]Silence, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, match_json, starts_at, ends_at, cron_expr, created_by, comment, created_at, federated FROM silences ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("list silences: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Silence
	for rows.Next() {
		var (
			s         Silence
			matchJSON string
			starts    int64
			ends      int64
			created   int64
			federated int64
		)
		if err := rows.Scan(&s.ID, &matchJSON, &starts, &ends, &s.CronExpr,
			&s.CreatedBy, &s.Comment, &created, &federated); err != nil {
			return nil, fmt.Errorf("scan silence: %w", err)
		}
		if err := json.Unmarshal([]byte(matchJSON), &s.Match); err != nil {
			return nil, fmt.Errorf("silence %d match_json: %w", s.ID, err)
		}
		s.StartsAt = time.UnixMilli(starts)
		s.EndsAt = time.UnixMilli(ends)
		s.CreatedAt = time.UnixMilli(created)
		s.Federated = federated != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

// InsertSilence persists s (ID assigned via RETURNING).
func (d *DB) InsertSilence(ctx context.Context, s *Silence) error {
	matchJSON, _ := json.Marshal(s.Match)
	fed := 0
	if s.Federated {
		fed = 1
	}
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO silences
		(match_json, starts_at, ends_at, cron_expr, created_by, comment, created_at, federated)
		VALUES (?,?,?,?,?,?,?,?) RETURNING id`),
		string(matchJSON), s.StartsAt.UnixMilli(), s.EndsAt.UnixMilli(), s.CronExpr,
		s.CreatedBy, s.Comment, nowMS(), fed).Scan(&s.ID)
	if err != nil {
		return fmt.Errorf("insert silence: %w", err)
	}
	return nil
}

// DeleteSilence removes a silence window.
func (d *DB) DeleteSilence(ctx context.Context, id int64) error {
	_, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM silences WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete silence: %w", err)
	}
	return nil
}

// ── notifications ──────────────────────────────────────────────────────

// InsertNotification persists n (title/body are the rendered final form).
func (d *DB) InsertNotification(ctx context.Context, n *Notification) error {
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	_, err := d.ExecContext(ctx, d.Rebind(`INSERT INTO notifications
		(id, event_id, rule_id, severity, title, body, lang, escalated, created_at, snapshot_url, source, source_ref, ai_status, trace_id, resolved)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`),
		n.ID, n.EventID, n.RuleID, n.Severity, n.Title, n.Body, n.Lang, b2i(n.Escalated), n.CreatedAt.UnixMilli(),
		n.SnapshotURL, n.Source, n.SourceRef, n.AIStatus, n.TraceID, b2i(n.Resolved))
	if err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	return nil
}

// notificationColumns is the stable SELECT list for notification rows.
const notificationColumns = `id, event_id, rule_id, severity, title, body, lang, escalated, created_at, snapshot_url, source, source_ref, read_at, ai_status, trace_id, resolved`

// scanNotification materializes one row (sql.Row / sql.Rows).
func scanNotification(sc interface{ Scan(dest ...any) error }) (*Notification, error) {
	var (
		n         Notification
		ruleID    sql.NullInt64
		createdAt int64
		readAt    sql.NullInt64
	)
	if err := sc.Scan(&n.ID, &n.EventID, &ruleID, &n.Severity, &n.Title, &n.Body,
		&n.Lang, &n.Escalated, &createdAt, &n.SnapshotURL, &n.Source, &n.SourceRef, &readAt,
		&n.AIStatus, &n.TraceID, &n.Resolved); err != nil {
		return nil, err
	}
	n.RuleID = ruleID.Int64
	n.CreatedAt = time.UnixMilli(createdAt)
	if readAt.Valid {
		t := time.UnixMilli(readAt.Int64)
		n.ReadAt = &t
	}
	return &n, nil
}

// NotificationFilter narrows ListNotifications; zero value = newest first.
type NotificationFilter struct {
	Since      int64
	Before     int64 // window upper bound (unix ms); 0 = unbounded
	Severity   string
	Limit      int
	UnreadOnly bool
}

// ListNotifications returns notifications newest first.
func (d *DB) ListNotifications(ctx context.Context, f NotificationFilter) ([]Notification, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT ` + notificationColumns + ` FROM notifications`
	args := []any{}
	var conds []string
	if f.Since > 0 {
		conds = append(conds, "created_at >= ?")
		args = append(args, f.Since)
	}
	if f.Before > 0 {
		conds = append(conds, "created_at < ?")
		args = append(args, f.Before)
	}
	if f.Severity != "" {
		conds = append(conds, "severity = ?")
		args = append(args, f.Severity)
	}
	if f.UnreadOnly {
		conds = append(conds, "read_at IS NULL")
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.QueryContext(ctx, d.Rebind(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			return nil, fmt.Errorf("scan notification: %w", err)
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

// MarkNotificationEscalated bumps severity and flags escalation.
func (d *DB) MarkNotificationEscalated(ctx context.Context, id, severity string) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE notifications SET severity = ?, escalated = 1 WHERE id = ?`), severity, id)
	if err != nil {
		return fmt.Errorf("mark notification escalated: %w", err)
	}
	return nil
}

// ── escalations ────────────────────────────────────────────────────────

// InsertEscalation schedules an upgrade timer.
func (d *DB) InsertEscalation(ctx context.Context, e *Escalation) error {
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO escalations
		(notification_id, dedup_key, due_at, fired, cancelled, created_at)
		VALUES (?,?,?,?,?,?) RETURNING id`),
		e.NotificationID, e.DedupKey, e.DueAt.UnixMilli(), 0, 0, nowMS()).Scan(&e.ID)
	if err != nil {
		return fmt.Errorf("insert escalation: %w", err)
	}
	return nil
}

// DueEscalations returns up to limit unfired, uncancelled escalations due at
// or before now (the sweeper's work list).
func (d *DB) DueEscalations(ctx context.Context, now time.Time, limit int) ([]Escalation, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, notification_id, dedup_key, due_at, fired, cancelled FROM escalations
		 WHERE fired = 0 AND cancelled = 0 AND due_at <= ? ORDER BY due_at ASC LIMIT ?`),
		now.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("due escalations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Escalation
	for rows.Next() {
		var e Escalation
		var due int64
		if err := rows.Scan(&e.ID, &e.NotificationID, &e.DedupKey, &due, &e.Fired, &e.Cancelled); err != nil {
			return nil, fmt.Errorf("scan escalation: %w", err)
		}
		e.DueAt = time.UnixMilli(due)
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkEscalationFired records that the escalation fired.
func (d *DB) MarkEscalationFired(ctx context.Context, id int64) error {
	_, err := d.ExecContext(ctx, d.Rebind(`UPDATE escalations SET fired = 1 WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("mark escalation fired: %w", err)
	}
	return nil
}

// CancelEscalationsByKey cancels all pending timers for a dedup key
// (resolved pairing) and returns how many were cancelled.
func (d *DB) CancelEscalationsByKey(ctx context.Context, dedupKey string) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE escalations SET cancelled = 1 WHERE dedup_key = ? AND fired = 0 AND cancelled = 0`), dedupKey)
	if err != nil {
		return 0, fmt.Errorf("cancel escalations: %w", err)
	}
	return res.RowsAffected()
}

// ── channels ───────────────────────────────────────────────────────────

// CountChannels reports the number of channel rows (seed emptiness check).
func (d *DB) CountChannels(ctx context.Context) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM channels`).Scan(&n)
	return n, err
}

// InsertChannel persists a channel row.
func (d *DB) InsertChannel(ctx context.Context, c *Channel) error {
	cfgJSON := d.encryptConfig(c.ConfigJSON)
	mode := c.Mode
	if mode == "" {
		mode = ChannelModeBroadcast
	}
	c.Mode = mode
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO channels
		(name, type, config_json, proxy, enabled, health_status, mode, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?) RETURNING id`),
		c.Name, c.Type, cfgJSON, c.Proxy, b2i(c.Enabled), "ok", mode, nowMS(), nowMS()).Scan(&c.ID)
	if err != nil {
		return fmt.Errorf("insert channel: %w", err)
	}
	return nil
}

// ListEnabledChannels returns enabled channels for dispatch (M4).
func (d *DB) ListEnabledChannels(ctx context.Context) ([]Channel, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, name, type, config_json, proxy, enabled, health_status, mode FROM channels WHERE enabled = 1 ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.ConfigJSON, &c.Proxy, &c.Enabled, &c.HealthStatus, &c.Mode); err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}
		out = append(out, c)
	}
	if err := d.decryptChannels(out); err != nil {
		return nil, err
	}
	return out, rows.Err()
}

// UpdateEventDedupCount bumps the merged-occurrence counter on the latest
// event row of a dedup key (dedup gate bookkeeping).
func (d *DB) UpdateEventDedupCount(ctx context.Context, dedupKey string, count int) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE events SET dedup_count = ? WHERE id = (
			SELECT id FROM events WHERE dedup_key = ? ORDER BY created_at DESC LIMIT 1)`),
		count, dedupKey)
	if err != nil {
		return fmt.Errorf("update dedup count: %w", err)
	}
	return nil
}

// SourceStats returns the newest event time (unix ms, 0 = none) and the
// 24h count for one source — the federation site card's liveness feed.
func (d *DB) SourceStats(ctx context.Context, source string) (int64, int64) {
	var last, count int64
	_ = d.QueryRowContext(ctx, d.Rebind(
		`SELECT COALESCE(MAX(created_at), 0), COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0) FROM events WHERE source = ?`),
		nowMS()-24*60*60*1000, source).Scan(&last, &count)
	return last, count
}
