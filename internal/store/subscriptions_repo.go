package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Subscription is one person's (or role's) slice of the notification
// stream (P2 subscription layer, migration 009): the selector picks which
// notifications, the channel plus recipient overrides say where, the quiet
// hours say when. An admin-maintained record, not an account (ADR-010).
type Subscription struct {
	ID    int64
	Name  string
	Match rule.Match
	// Channel names an existing channel: its type and credentials carry the
	// delivery. Overrides replace that channel's recipient fields for this
	// subscriber (ntfy topic, e-mail address, chat id, ...); empty = the
	// channel exactly as configured.
	Channel   string
	Overrides map[string]string
	// QuietHours is a daily "HH:MM-HH:MM" window (wraps midnight) in the
	// render timezone; "" = never quiet. Inside it critical breaks through
	// when CriticalBypass is set, error is held for the summary sent when the
	// window ends, warning and below are held too (QuietDigest) or dropped.
	QuietHours     string
	CriticalBypass bool
	QuietDigest    bool
	NotifyResolved bool
	Enabled        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

const subscriptionColumns = `id, name, match_json, channel, overrides_json, quiet_hours,
	critical_bypass, quiet_digest, notify_resolved, enabled, created_at, updated_at`

func (d *DB) scanSubscription(row interface{ Scan(...any) error }) (*Subscription, error) {
	var (
		s                 Subscription
		matchJSON, ovJSON string
		created, updated  int64
	)
	if err := row.Scan(&s.ID, &s.Name, &matchJSON, &s.Channel, &ovJSON, &s.QuietHours,
		&s.CriticalBypass, &s.QuietDigest, &s.NotifyResolved, &s.Enabled, &created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(matchJSON), &s.Match); err != nil {
		return nil, fmt.Errorf("subscription %s match_json: %w", s.Name, err)
	}
	if d.crypto != nil {
		dec, err := d.crypto.DecryptConfig(ovJSON)
		if err != nil {
			return nil, fmt.Errorf("subscription %q overrides: %w — check crypto.key / MIBEEBELL_KEY", s.Name, err)
		}
		ovJSON = dec
	}
	if err := json.Unmarshal([]byte(ovJSON), &s.Overrides); err != nil {
		return nil, fmt.Errorf("subscription %s overrides_json: %w", s.Name, err)
	}
	if len(s.Overrides) == 0 {
		s.Overrides = nil
	}
	s.CreatedAt = time.UnixMilli(created)
	s.UpdatedAt = time.UnixMilli(updated)
	return &s, nil
}

// overridesJSON encodes (and seals, when a cipher is installed) the
// recipient overrides; nil encodes as an empty object.
func (d *DB) overridesJSON(ov map[string]string) string {
	if ov == nil {
		ov = map[string]string{}
	}
	b, _ := json.Marshal(ov)
	return d.encryptConfig(string(b))
}

// ListSubscriptions returns every subscription ordered by id.
func (d *DB) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Subscription
	for rows.Next() {
		s, err := d.scanSubscription(rows)
		if err != nil {
			return nil, fmt.Errorf("scan subscription: %w", err)
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// GetSubscription returns one subscription (sql.ErrNoRows when absent).
func (d *DB) GetSubscription(ctx context.Context, id int64) (*Subscription, error) {
	row := d.QueryRowContext(ctx, d.Rebind(`SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = ?`), id)
	s, err := d.scanSubscription(row)
	if err != nil {
		return nil, fmt.Errorf("get subscription: %w", err)
	}
	return s, nil
}

// InsertSubscription persists s (ID assigned via RETURNING, ADR-026).
func (d *DB) InsertSubscription(ctx context.Context, s *Subscription) error {
	matchJSON, _ := json.Marshal(s.Match)
	now := nowMS()
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO subscriptions
		(name, match_json, channel, overrides_json, quiet_hours, critical_bypass, quiet_digest,
		 notify_resolved, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING id`),
		s.Name, string(matchJSON), s.Channel, d.overridesJSON(s.Overrides), s.QuietHours,
		b2i(s.CriticalBypass), b2i(s.QuietDigest), b2i(s.NotifyResolved), b2i(s.Enabled), now, now).Scan(&s.ID)
	if err != nil {
		return fmt.Errorf("insert subscription: %w", err)
	}
	s.CreatedAt, s.UpdatedAt = time.UnixMilli(now), time.UnixMilli(now)
	return nil
}

// UpdateSubscription replaces the mutable fields (sql.ErrNoRows when absent).
func (d *DB) UpdateSubscription(ctx context.Context, s *Subscription) error {
	matchJSON, _ := json.Marshal(s.Match)
	res, err := d.ExecContext(ctx, d.Rebind(`UPDATE subscriptions SET
		name = ?, match_json = ?, channel = ?, overrides_json = ?, quiet_hours = ?, critical_bypass = ?,
		quiet_digest = ?, notify_resolved = ?, enabled = ?, updated_at = ? WHERE id = ?`),
		s.Name, string(matchJSON), s.Channel, d.overridesJSON(s.Overrides), s.QuietHours,
		b2i(s.CriticalBypass), b2i(s.QuietDigest), b2i(s.NotifyResolved), b2i(s.Enabled), nowMS(), s.ID)
	if err != nil {
		return fmt.Errorf("update subscription: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteSubscription removes a subscription and discards what it still
// holds for a quiet-hours summary (the delivered/dropped ledger stays).
func (d *DB) DeleteSubscription(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM subscriptions WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete subscription: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM notification_recipients
		WHERE subscription_id = ? AND outcome = ? AND flushed_at IS NULL`), id, RecipientHeld); err != nil {
		return fmt.Errorf("discard held for subscription %d: %w", id, err)
	}
	return nil
}

// ── fan-out ledger ─────────────────────────────────────────────────────

// Recipient outcomes recorded in the fan-out ledger.
//
// Immediate deliveries are queued first and settled by the dispatcher
// callback (sent / failed) — a channel failure or full queue is never
// recorded as delivered (#114). RecipientDelivered is kept as the decide()
// verdict and for reading legacy ledger rows.
const (
	RecipientQueued    = "queued"        // enqueued for the dispatcher
	RecipientSent      = "sent"          // dispatcher confirmed delivery
	RecipientFailed    = "failed"        // dispatcher reported failure / skip
	RecipientDelivered = "delivered"     // legacy: handed off before status split; also Decide() verdict
	RecipientHeld      = "held"          // quiet hours: goes out in the window-end summary
	RecipientDropped   = "dropped:quiet" // quiet hours: low severity, digest off
)

// Recipient is one (notification, subscription) fan-out decision.
type Recipient struct {
	ID             int64
	NotificationID string
	SubscriptionID int64
	DedupKey       string
	Outcome        string
	CreatedAt      time.Time
}

// InsertRecipient records a fan-out decision.
func (d *DB) InsertRecipient(ctx context.Context, r Recipient) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	if _, err := d.ExecContext(ctx, d.Rebind(`INSERT INTO notification_recipients
		(notification_id, subscription_id, dedup_key, outcome, created_at) VALUES (?,?,?,?,?)`),
		r.NotificationID, r.SubscriptionID, r.DedupKey, r.Outcome, r.CreatedAt.UnixMilli()); err != nil {
		return fmt.Errorf("insert recipient: %w", err)
	}
	return nil
}

// UpdateRecipientOutcome settles a queued ledger row with the dispatcher's
// delivery result ("sent" / "failed"). Legacy rows and non-queued outcomes
// (held / dropped) are untouched; a missing row is a no-op.
func (d *DB) UpdateRecipientOutcome(ctx context.Context, notificationID string, subscriptionID int64, outcome string) error {
	if notificationID == "" || subscriptionID == 0 || outcome == "" {
		return nil
	}
	_, err := d.ExecContext(ctx, d.Rebind(`
		UPDATE notification_recipients SET outcome = ?
		WHERE notification_id = ? AND subscription_id = ? AND outcome IN (?, ?)`),
		outcome, notificationID, subscriptionID, RecipientQueued, RecipientDelivered)
	if err != nil {
		return fmt.Errorf("update recipient outcome: %w", err)
	}
	return nil
}

// SubscriptionsWithHeld lists the subscriptions that have unflushed held
// rows waiting for their quiet-hours summary.
func (d *DB) SubscriptionsWithHeld(ctx context.Context) ([]int64, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT DISTINCT subscription_id FROM notification_recipients
		WHERE outcome = ? AND flushed_at IS NULL ORDER BY subscription_id`), RecipientHeld)
	if err != nil {
		return nil, fmt.Errorf("subscriptions with held: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan held subscription: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// HeldItem is a held notification as the quiet-hours summary needs it.
type HeldItem struct {
	ID             int64 // ledger row
	NotificationID string
	DedupKey       string
	Severity       string
	Title          string
	Source         string
	Resolved       bool
	CreatedAt      time.Time
}

// HeldRecipients returns a subscription's unflushed held notifications,
// oldest first.
func (d *DB) HeldRecipients(ctx context.Context, subscriptionID int64) ([]HeldItem, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(`
		SELECT r.id, r.notification_id, r.dedup_key, n.severity, n.title, n.source, n.resolved, n.created_at
		FROM notification_recipients r JOIN notifications n ON n.id = r.notification_id
		WHERE r.subscription_id = ? AND r.outcome = ? AND r.flushed_at IS NULL
		ORDER BY n.created_at ASC, r.id ASC`), subscriptionID, RecipientHeld)
	if err != nil {
		return nil, fmt.Errorf("held recipients: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []HeldItem
	for rows.Next() {
		var h HeldItem
		var created int64
		if err := rows.Scan(&h.ID, &h.NotificationID, &h.DedupKey, &h.Severity, &h.Title, &h.Source,
			&h.Resolved, &created); err != nil {
			return nil, fmt.Errorf("scan held recipient: %w", err)
		}
		h.CreatedAt = time.UnixMilli(created)
		out = append(out, h)
	}
	return out, rows.Err()
}

// MarkRecipientsFlushed stamps held rows as sent in a summary (or
// discarded); they leave the held queue but stay in the ledger.
func (d *DB) MarkRecipientsFlushed(ctx context.Context, ids []int64, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, at.UnixMilli())
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	if _, err := d.ExecContext(ctx, d.Rebind(`UPDATE notification_recipients SET flushed_at = ?
		WHERE id IN (`+strings.Join(marks, ",")+`)`), args...); err != nil {
		return fmt.Errorf("mark recipients flushed: %w", err)
	}
	return nil
}

// SubscriptionStat counts one subscription's fan-out decisions and its
// delivery attempts inside a window (the subscriptions page).
type SubscriptionStat struct {
	Delivered, Held, Dropped int64 // fan-out decisions
	Sent, Failed             int64 // delivery attempts made on its behalf
}

// ListSubscriptionStats aggregates per subscription for rows created at or
// after sinceMS (plain GROUP BY, ADR-026).
func (d *DB) ListSubscriptionStats(ctx context.Context, sinceMS int64) (map[int64]SubscriptionStat, error) {
	out := map[int64]SubscriptionStat{}
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT subscription_id, outcome, COUNT(*)
		FROM notification_recipients WHERE created_at >= ? GROUP BY subscription_id, outcome`), sinceMS)
	if err != nil {
		return nil, fmt.Errorf("subscription stats: %w", err)
	}
	for rows.Next() {
		var id, n int64
		var outcome string
		if err := rows.Scan(&id, &outcome, &n); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan subscription stat: %w", err)
		}
		st := out[id]
		switch outcome {
		case RecipientSent, RecipientDelivered:
			st.Delivered += n
		case RecipientHeld:
			st.Held += n
		case RecipientDropped:
			st.Dropped += n
		}
		out[id] = st
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("subscription stats: %w", err)
	}

	rows, err = d.QueryContext(ctx, d.Rebind(`SELECT subscription_id, status, COUNT(*)
		FROM deliveries WHERE subscription_id <> 0 AND created_at >= ? GROUP BY subscription_id, status`), sinceMS)
	if err != nil {
		return nil, fmt.Errorf("subscription delivery stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, n int64
		var status string
		if err := rows.Scan(&id, &status, &n); err != nil {
			return nil, fmt.Errorf("scan subscription delivery stat: %w", err)
		}
		st := out[id]
		switch status {
		case "sent":
			st.Sent += n
		case "failed":
			st.Failed += n
		}
		out[id] = st
	}
	return out, rows.Err()
}

// LastFiringEvent returns the event behind the newest firing (non-recovery)
// notification of a dedup key — the alarm a recovery closes; nil when the
// key never notified (or the event was pruned).
func (d *DB) LastFiringEvent(ctx context.Context, dedupKey string) (*bellapi.Event, error) {
	var eventID string
	err := d.QueryRowContext(ctx, d.Rebind(`
		SELECT n.event_id FROM notifications n
		JOIN events e ON e.id = n.event_id
		WHERE e.dedup_key = ? AND n.resolved = 0
		ORDER BY n.created_at DESC LIMIT 1`), dedupKey).Scan(&eventID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("last firing event: %w", err)
	}
	ev, err := d.GetEvent(ctx, eventID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return ev, err
}

// DeleteRecipientsOlderThan prunes the fan-out ledger (retention job, same
// window as notifications). Unflushed held rows are kept: they still owe a
// summary.
func (d *DB) DeleteRecipientsOlderThan(ctx context.Context, cutoffMS int64) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM notification_recipients
		WHERE created_at < ? AND NOT (outcome = ? AND flushed_at IS NULL)`), cutoffMS, RecipientHeld)
	if err != nil {
		return 0, fmt.Errorf("delete old recipients: %w", err)
	}
	return res.RowsAffected()
}

// NotificationsForSubscription returns the notification IDs a subscriber's
// ledger mentions (delivered, held or dropped alike — all three are "the
// person's notifications"), newest first, for the per-person history view.
// A nonexistent subscription id answers an empty list, not an error.
func (d *DB) NotificationsForSubscription(ctx context.Context, subscriptionID int64, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.QueryContext(ctx, d.Rebind(`
		SELECT r.notification_id FROM notification_recipients r
		WHERE r.subscription_id = ?
		ORDER BY r.created_at DESC, r.id DESC LIMIT ?`), subscriptionID, limit)
	if err != nil {
		return nil, fmt.Errorf("notifications for subscription: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan notification for subscription: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
