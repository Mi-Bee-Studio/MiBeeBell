package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// NotifiedState is what the user last saw for a dedup key: the state of
// the newest notification created for any event carrying that key.
type NotifiedState string

const (
	// NotifiedNone means no notification was ever created for the key.
	NotifiedNone NotifiedState = "none"
	// NotifiedFiring means the newest notification is a firing alert.
	NotifiedFiring NotifiedState = "firing"
	// NotifiedResolved means the newest notification is a resolve.
	NotifiedResolved NotifiedState = "resolved"
)

// LastNotifiedState reports what the user last saw for a dedup key. The
// cooldown gate asks before dropping a firing: a key last seen resolved is
// re-opening, not repeating, so it must be deferred rather than eaten.
func (d *DB) LastNotifiedState(ctx context.Context, dedupKey string) (NotifiedState, error) {
	var resolvedAt sql.NullInt64
	err := d.QueryRowContext(ctx, d.Rebind(`
		SELECT e.resolved_at FROM notifications n
		JOIN events e ON e.id = n.event_id
		WHERE e.dedup_key = ?
		ORDER BY n.created_at DESC LIMIT 1`), dedupKey).Scan(&resolvedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return NotifiedNone, nil
	}
	if err != nil {
		return "", fmt.Errorf("last notified state: %w", err)
	}
	if resolvedAt.Valid {
		return NotifiedResolved, nil
	}
	return NotifiedFiring, nil
}

// CooldownDeferral is one firing held back by the cooldown gate until its
// window ends (migration 007): the gate defers a firing that re-opens an
// alert the user last saw resolved, the runner delivers it when due unless
// a resolve of the same key cancelled it first.
type CooldownDeferral struct {
	DedupKey string
	EventID  string
	RuleID   int64
	DueAt    time.Time
}

// UpsertCooldownDeferral holds an event for delivery at DueAt. A later
// firing of the same key replaces the event (deliver the newest content)
// but never pushes the due time out: the window that deferred the first
// re-opening also bounds the delay of every later one.
func (d *DB) UpsertCooldownDeferral(ctx context.Context, c CooldownDeferral) error {
	_, err := d.ExecContext(ctx, d.Rebind(`
		INSERT INTO cooldown_deferrals (dedup_key, event_id, rule_id, due_at, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(dedup_key) DO UPDATE SET
			event_id = excluded.event_id,
			rule_id = excluded.rule_id`),
		c.DedupKey, c.EventID, c.RuleID, c.DueAt.UnixMilli(), nowMS())
	if err != nil {
		return fmt.Errorf("upsert cooldown deferral: %w", err)
	}
	return nil
}

// DueCooldownDeferrals returns up to limit deferrals due at or before now,
// oldest first (the sweeper's work list).
func (d *DB) DueCooldownDeferrals(ctx context.Context, now time.Time, limit int) ([]CooldownDeferral, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.QueryContext(ctx, d.Rebind(`
		SELECT dedup_key, event_id, rule_id, due_at FROM cooldown_deferrals
		WHERE due_at <= ? ORDER BY due_at ASC LIMIT ?`), now.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("due cooldown deferrals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []CooldownDeferral
	for rows.Next() {
		var c CooldownDeferral
		var due int64
		if err := rows.Scan(&c.DedupKey, &c.EventID, &c.RuleID, &due); err != nil {
			return nil, fmt.Errorf("scan cooldown deferral: %w", err)
		}
		c.DueAt = time.UnixMilli(due)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ClaimCooldownDeferral removes the deferral for delivery and reports
// whether this caller owns it. The event id guards the hand-off: if a newer
// firing replaced the row after it was listed, the claim fails and the next
// sweep delivers the newer event instead of the stale one.
func (d *DB) ClaimCooldownDeferral(ctx context.Context, dedupKey, eventID string) (bool, error) {
	res, err := d.ExecContext(ctx, d.Rebind(
		`DELETE FROM cooldown_deferrals WHERE dedup_key = ? AND event_id = ?`), dedupKey, eventID)
	if err != nil {
		return false, fmt.Errorf("claim cooldown deferral: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim cooldown deferral: %w", err)
	}
	return n == 1, nil
}

// CancelCooldownDeferral drops the pending deferral of a dedup key (a
// resolve arrived: the re-opened alert is over before it was shown) and
// reports whether one existed.
func (d *DB) CancelCooldownDeferral(ctx context.Context, dedupKey string) (bool, error) {
	res, err := d.ExecContext(ctx, d.Rebind(
		`DELETE FROM cooldown_deferrals WHERE dedup_key = ?`), dedupKey)
	if err != nil {
		return false, fmt.Errorf("cancel cooldown deferral: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("cancel cooldown deferral: %w", err)
	}
	return n > 0, nil
}
