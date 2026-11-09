package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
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
	// SubscriptionID names the subscriber this attempt was made for (0 = the
	// rule's own channel delivery).
	SubscriptionID int64
	CreatedAt      time.Time
}

// InsertDelivery records one audit row (RETURNING id).
func (d *DB) InsertDelivery(ctx context.Context, dl *Delivery) error {
	if dl.CreatedAt.IsZero() {
		dl.CreatedAt = time.Now()
	}
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO deliveries
		(notification_id, channel_name, status, attempt, response_code, error, subscription_id, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?) RETURNING id`),
		dl.NotificationID, dl.ChannelName, dl.Status, dl.Attempt, dl.ResponseCode, dl.Error, dl.SubscriptionID,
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
		`SELECT id, notification_id, channel_name, status, attempt, response_code, error, subscription_id, created_at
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
			&dl.Attempt, &dl.ResponseCode, &dl.Error, &dl.SubscriptionID, &created); err != nil {
			return nil, fmt.Errorf("scan delivery: %w", err)
		}
		dl.CreatedAt = time.UnixMilli(created)
		out = append(out, dl)
	}
	return out, rows.Err()
}

// DeliveryStat is one channel's delivery outcome counters inside a
// window (the channel health towers in the web UI).
type DeliveryStat struct {
	Channel string
	Sent    int64
	Failed  int64
	Skipped int64 // skipped:* statuses (cooldown / dedup / silence)
}

// ListDeliveryStats aggregates delivery outcomes per channel for rows
// created at or after sinceMS (unix milliseconds). Plain ANSI
// (GROUP BY + COUNT, ADR-026); skipped:* folds into Skipped.
func (d *DB) ListDeliveryStats(ctx context.Context, sinceMS int64) ([]DeliveryStat, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT channel_name, status, COUNT(*)
		 FROM deliveries WHERE created_at >= ?
		 GROUP BY channel_name, status`), sinceMS)
	if err != nil {
		return nil, fmt.Errorf("list delivery stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byChannel := map[string]*DeliveryStat{}
	for rows.Next() {
		var ch, status string
		var n int64
		if err := rows.Scan(&ch, &status, &n); err != nil {
			return nil, fmt.Errorf("scan delivery stat: %w", err)
		}
		st := byChannel[ch]
		if st == nil {
			st = &DeliveryStat{Channel: ch}
			byChannel[ch] = st
		}
		switch {
		case status == "sent":
			st.Sent += n
		case status == "failed":
			st.Failed += n
		case strings.HasPrefix(status, "skipped"):
			st.Skipped += n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list delivery stats: %w", err)
	}
	out := make([]DeliveryStat, 0, len(byChannel))
	for _, st := range byChannel {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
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
