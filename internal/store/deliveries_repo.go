package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
)

// Delivery is one delivery attempt audit row (docs/data-model.md).
type Delivery struct {
	ID             int64
	NotificationID string
	ChannelName    string
	Status         string // sent | failed | skipped:*
	Attempt        int
	ResponseCode   int
	Error          string
	CreatedAt      time.Time
}

// InsertDelivery records one audit row (RETURNING id).
func (d *DB) InsertDelivery(ctx context.Context, dl *Delivery) error {
	if dl.CreatedAt.IsZero() {
		dl.CreatedAt = time.Now()
	}
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO deliveries
		(notification_id, channel_name, status, attempt, response_code, error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?) RETURNING id`),
		dl.NotificationID, dl.ChannelName, dl.Status, dl.Attempt, dl.ResponseCode, dl.Error,
		dl.CreatedAt.UnixMilli(), nowMS()).Scan(&dl.ID)
	if err != nil {
		return fmt.Errorf("insert delivery: %w", err)
	}
	return nil
}

// ListDeliveries returns audit rows for a notification, newest first.
func (d *DB) ListDeliveries(ctx context.Context, notificationID string, limit int) ([]Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, notification_id, channel_name, status, attempt, response_code, error, created_at
		 FROM deliveries WHERE notification_id = ? ORDER BY id DESC LIMIT ?`), notificationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Delivery
	for rows.Next() {
		var dl Delivery
		var created int64
		if err := rows.Scan(&dl.ID, &dl.NotificationID, &dl.ChannelName, &dl.Status,
			&dl.Attempt, &dl.ResponseCode, &dl.Error, &created); err != nil {
			return nil, fmt.Errorf("scan delivery: %w", err)
		}
		dl.CreatedAt = time.UnixMilli(created)
		out = append(out, dl)
	}
	return out, rows.Err()
}

// GetNotification fetches one notification (escalation firing path).
func (d *DB) GetNotification(ctx context.Context, id string) (*Notification, error) {
	row := d.QueryRowContext(ctx, d.Rebind(
		`SELECT `+notificationColumns+` FROM notifications WHERE id = ?`), id)
	n, err := scanNotification(row)
	if err != nil {
		return nil, fmt.Errorf("get notification: %w", err)
	}
	return n, nil
}

// GetRule fetches one rule by id (escalation firing path).
func (d *DB) GetRule(ctx context.Context, id int64) (*rule.Rule, error) {
	row := d.QueryRowContext(ctx, d.Rebind(
		`SELECT `+ruleColumns+` FROM rules WHERE id = ?`), id)
	r, err := scanRule(row)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateChannelHealth marks a channel ok|degraded (health probe result).
func (d *DB) UpdateChannelHealth(ctx context.Context, name, status string) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE channels SET health_status = ?, last_probe_at = ?, updated_at = ? WHERE name = ?`),
		status, nowMS(), nowMS(), name)
	if err != nil {
		return fmt.Errorf("update channel health: %w", err)
	}
	return nil
}
