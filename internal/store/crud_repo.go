package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
)

// UpdateRule replaces the mutable fields of a rule (API PUT).
func (d *DB) UpdateRule(ctx context.Context, r *rule.Rule) error {
	matchJSON, _ := json.Marshal(r.Match)
	chans, _ := json.Marshal(nonNil(r.Channels))
	esc := any(nil)
	if len(r.EscalateTo) > 0 {
		b, _ := json.Marshal(r.EscalateTo)
		esc = string(b)
	}
	res, err := d.ExecContext(ctx, d.Rebind(`UPDATE rules SET
		name = ?, match_json = ?, channels = ?, cooldown_seconds = ?, dedup_seconds = ?,
		escalate_after_seconds = ?, escalate_to = ?, persist_filter = ?, notify_resolved = ?,
		enabled = ?, priority = ?, updated_at = ? WHERE id = ?`),
		r.Name, string(matchJSON), string(chans), r.CooldownSeconds, r.DedupSeconds,
		r.EscalateAfterSeconds, esc, r.PersistFilter, b2i(r.NotifyResolved),
		b2i(r.Enabled), r.Priority, nowMS(), r.ID)
	if err != nil {
		return fmt.Errorf("update rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteRule removes a rule.
func (d *DB) DeleteRule(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM rules WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListChannels returns every channel row (admin view; credentials masked
// by the API layer).
func (d *DB) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, name, type, config_json, proxy, enabled, health_status FROM channels ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.ConfigJSON, &c.Proxy, &c.Enabled, &c.HealthStatus); err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}
		out = append(out, c)
	}
	if err := d.decryptChannels(out); err != nil {
		return nil, err
	}
	return out, rows.Err()
}

// GetChannel returns one channel row by id (decrypted).
func (d *DB) GetChannel(ctx context.Context, id int64) (Channel, error) {
	var c Channel
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT id, name, type, config_json, proxy, enabled, health_status FROM channels WHERE id = ?`), id).
		Scan(&c.ID, &c.Name, &c.Type, &c.ConfigJSON, &c.Proxy, &c.Enabled, &c.HealthStatus)
	if err != nil {
		return Channel{}, fmt.Errorf("get channel: %w", err)
	}
	if err := d.decryptChannels([]Channel{c}); err != nil {
		return Channel{}, err
	}
	return c, nil
}

// UpdateChannel replaces the mutable fields of a channel.
func (d *DB) UpdateChannel(ctx context.Context, c *Channel) error {
	cfgJSON := d.encryptConfig(c.ConfigJSON)
	res, err := d.ExecContext(ctx, d.Rebind(`UPDATE channels SET
		name = ?, type = ?, config_json = ?, proxy = ?, enabled = ?, updated_at = ? WHERE id = ?`),
		c.Name, c.Type, cfgJSON, c.Proxy, b2i(c.Enabled), nowMS(), c.ID)
	if err != nil {
		return fmt.Errorf("update channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteChannel removes a channel.
func (d *DB) DeleteChannel(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM channels WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// InsertFeedback records a notification reaction (v0.2 Scout buttons).
func (d *DB) InsertFeedback(ctx context.Context, notificationID, action, actor string) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`INSERT INTO feedback (notification_id, action, actor, created_at) VALUES (?,?,?,?)`),
		notificationID, action, actor, nowMS())
	if err != nil {
		return fmt.Errorf("insert feedback: %w", err)
	}
	return nil
}

// EscalationsPending counts unfired, uncancelled timers (metrics gauge).
func (d *DB) EscalationsPending(ctx context.Context) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM escalations WHERE fired = 0 AND cancelled = 0`).Scan(&n)
	return n, err
}

// CountEvents reports total stored events (retention sanity metric).
func (d *DB) CountEvents(ctx context.Context) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM events`).Scan(&n)
	return n, err
}

// DeleteNotificationsOlderThan prunes notification history (retention job).
// Notifications still referenced by feedback are kept — feedback is
// permanent by design (ADR-020) and carries the FK. The other children
// (escalation timers, which are never pruned on their own, and delivery
// rows, kept forever when deliveries retention is off) go with their
// notification: left behind, their foreign keys failed the whole DELETE.
func (d *DB) DeleteNotificationsOlderThan(ctx context.Context, cutoffMS int64) (int64, error) {
	const doomed = `SELECT id FROM notifications
		WHERE created_at < ? AND id NOT IN (SELECT notification_id FROM feedback)`
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("delete old notifications: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, child := range []string{"escalations", "deliveries"} {
		if _, err := tx.ExecContext(ctx, d.Rebind(`DELETE FROM `+child+
			` WHERE notification_id IN (`+doomed+`)`), cutoffMS); err != nil {
			return 0, fmt.Errorf("delete old notifications (%s): %w", child, err)
		}
	}
	res, err := tx.ExecContext(ctx, d.Rebind(`DELETE FROM notifications WHERE id IN (`+doomed+`)`), cutoffMS)
	if err != nil {
		return 0, fmt.Errorf("delete old notifications: %w", err)
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("delete old notifications: %w", err)
	}
	return n, nil
}

// DeleteDeliveriesOlderThan prunes delivery audit history (retention job).
func (d *DB) DeleteDeliveriesOlderThan(ctx context.Context, cutoffMS int64) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM deliveries WHERE created_at < ?`), cutoffMS)
	if err != nil {
		return 0, fmt.Errorf("delete old deliveries: %w", err)
	}
	return res.RowsAffected()
}
