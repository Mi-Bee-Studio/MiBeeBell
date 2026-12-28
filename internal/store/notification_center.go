package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Feedback is a notification reaction (notification buttons / UI, api.md §2).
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
		`SELECT `+notificationColumns+` FROM notifications WHERE event_id = ? ORDER BY created_at DESC`), eventID)
	return scanNotification(row)
}

// FiringPair identifies the alarm a recovery closes: the newest firing
// (non-recovery) notification of a dedup key, with its rule id and the
// original event's severity (not the post-escalation bumped notification
// severity). nil when the key never notified or the event was pruned.
type FiringPair struct {
	NotificationID string
	RuleID         int64
	Severity       string
}

// LastFiringPair resolves the pairing record for a recovery by dedup_key.
func (d *DB) LastFiringPair(ctx context.Context, dedupKey string) (*FiringPair, error) {
	var (
		p      FiringPair
		ruleID sql.NullInt64
	)
	err := d.QueryRowContext(ctx, d.Rebind(`
		SELECT n.id, n.rule_id, e.severity FROM notifications n
		JOIN events e ON e.id = n.event_id
		WHERE e.dedup_key = ? AND n.resolved = 0
		ORDER BY n.created_at DESC, n.id DESC LIMIT 1`), dedupKey).Scan(&p.NotificationID, &ruleID, &p.Severity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("last firing pair: %w", err)
	}
	p.RuleID = ruleID.Int64
	return &p, nil
}

// LastFiringEscalated reports whether the newest firing (non-recovery)
// notification of a dedup key was escalated — i.e. whether the episode a
// resolve is closing paged the rule's escalate_to channels, which must
// then hear the recovery too. No firing notification at all = false.
func (d *DB) LastFiringEscalated(ctx context.Context, dedupKey string) (bool, error) {
	var escalated bool
	err := d.QueryRowContext(ctx, d.Rebind(`
		SELECT n.escalated FROM notifications n
		JOIN events e ON e.id = n.event_id
		WHERE e.dedup_key = ? AND n.resolved = 0
		ORDER BY n.created_at DESC LIMIT 1`), dedupKey).Scan(&escalated)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("last firing escalated: %w", err)
	}
	return escalated, nil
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
