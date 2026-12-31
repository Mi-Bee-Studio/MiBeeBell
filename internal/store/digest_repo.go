package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// digestName is the single digest's state key ("daily"); more cadences
// (weekly) can coexist in the same table later.
const digestName = "daily"

// GetDigestLastDay returns the last local date ("2006-01-02") a digest
// was recorded for (” = never).
func (d *DB) GetDigestLastDay(ctx context.Context) (string, error) {
	var day string
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT last_day FROM digest_state WHERE name = ?`), digestName).Scan(&day)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("get digest last day: %w", err)
	}
	return day, nil
}

// MarkDigestSent records the day ("2006-01-02") as handled: delivered, or
// resolved as skipped below min count so the runner does not retry all day.
func (d *DB) MarkDigestSent(ctx context.Context, day string, sentMS int64) error {
	_, err := d.ExecContext(ctx, d.Rebind(`
		INSERT INTO digest_state (name, last_day, last_sent_ms)
		VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET last_day = excluded.last_day, last_sent_ms = excluded.last_sent_ms`),
		digestName, day, sentMS)
	if err != nil {
		return fmt.Errorf("mark digest sent: %w", err)
	}
	return nil
}
