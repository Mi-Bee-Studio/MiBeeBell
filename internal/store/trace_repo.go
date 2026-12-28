package store

import (
	"context"
	"fmt"
	"time"
)

// TraceRecipient is one notification_recipients row joined with its
// subscription name for the per-notification trace drill-down (#125).
type TraceRecipient struct {
	ID               int64  `json:"ID"`
	NotificationID   string `json:"NotificationID"`
	SubscriptionID   int64  `json:"SubscriptionID"`
	SubscriptionName string `json:"SubscriptionName"`
	DedupKey         string `json:"DedupKey"`
	Outcome          string `json:"Outcome"`
	FlushedAt        *int64 `json:"FlushedAt,omitempty"`
	CreatedAt        int64  `json:"CreatedAt"`
}

// ListNotificationRecipients returns the per-subscriber fan-out ledger for
// one notification, oldest first.
func (d *DB) ListNotificationRecipients(ctx context.Context, notificationID string) ([]TraceRecipient, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT r.id, r.notification_id, r.subscription_id,
		COALESCE(s.name, ''), r.dedup_key, r.outcome, r.flushed_at, r.created_at
		FROM notification_recipients r LEFT JOIN subscriptions s ON s.id = r.subscription_id
		WHERE r.notification_id = ? ORDER BY r.id ASC`), notificationID)
	if err != nil {
		return nil, fmt.Errorf("list notification recipients: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []TraceRecipient
	for rows.Next() {
		var r TraceRecipient
		var flushed *int64
		if err := rows.Scan(&r.ID, &r.NotificationID, &r.SubscriptionID, &r.SubscriptionName, &r.DedupKey, &r.Outcome, &flushed, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan notification recipient: %w", err)
		}
		if flushed != nil {
			v := *flushed
			r.FlushedAt = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListEscalationsForNotification returns every escalation timer bound to a
// notification (trace drill-down, #125).
func (d *DB) ListEscalationsForNotification(ctx context.Context, notificationID string) ([]Escalation, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT id, notification_id, dedup_key, due_at, fired, cancelled
		FROM escalations WHERE notification_id = ? ORDER BY id ASC`), notificationID)
	if err != nil {
		return nil, fmt.Errorf("list escalations for notification: %w", err)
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
