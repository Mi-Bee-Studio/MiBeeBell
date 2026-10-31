package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Feedback is a notification reaction (Scout buttons / UI, api.md §2).
type Feedback struct {
	ID             int64
	NotificationID string
	Action         string // confirm | false_positive | ack
	Actor          string
	CreatedAt      time.Time
}

// MarkNotificationRead sets read_at on one notification (api.md §4).
// Marking an already-read notification is a no-op success; an unknown id
// returns sql.ErrNoRows.
func (d *DB) MarkNotificationRead(ctx context.Context, id string) error {
	var exists int
	if err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT 1 FROM notifications WHERE id = ?`), id).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("mark read: %w", err)
		}
		return fmt.Errorf("mark read: %w", err)
	}
	if _, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE notifications SET read_at = ? WHERE id = ? AND read_at IS NULL`),
		nowMS(), id); err != nil {
		return fmt.Errorf("mark read: %w", err)
	}
	return nil
}

// LatestNotificationForEvent resolves the newest notification produced for
// an event (feedback endpoint resolves event id → notification id).
func (d *DB) LatestNotificationForEvent(ctx context.Context, eventID string) (*Notification, error) {
	row := d.QueryRowContext(ctx, d.Rebind(
		`SELECT id, event_id, rule_id, severity, title, body, lang, escalated, created_at, snapshot_url, source, source_ref, read_at, ai_status, trace_id
		 FROM notifications WHERE event_id = ? ORDER BY created_at DESC`), eventID)
	return scanNotification(row)
}

// ListFeedback returns the reactions recorded for one notification.
func (d *DB) ListFeedback(ctx context.Context, notificationID string) ([]Feedback, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, notification_id, action, actor, created_at FROM feedback
		 WHERE notification_id = ? ORDER BY id`), notificationID)
	if err != nil {
		return nil, fmt.Errorf("list feedback: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Feedback
	for rows.Next() {
		var f Feedback
		var created int64
		if err := rows.Scan(&f.ID, &f.NotificationID, &f.Action, &f.Actor, &created); err != nil {
			return nil, fmt.Errorf("scan feedback: %w", err)
		}
		f.CreatedAt = time.UnixMilli(created)
		out = append(out, f)
	}
	return out, rows.Err()
}
