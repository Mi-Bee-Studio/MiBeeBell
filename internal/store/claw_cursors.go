package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GetClawCursor returns the persisted iLink getUpdates cursor for a ClawBot
// bot identity; an unknown bot yields ("", nil) so the first poll starts with
// an empty get_updates_buf.
func (d *DB) GetClawCursor(ctx context.Context, botID string) (string, error) {
	var buf string
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT get_updates_buf FROM claw_cursors WHERE bot_id = ?`), botID).Scan(&buf)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get claw cursor: %w", err)
	}
	return buf, nil
}

// SetClawCursor upserts the iLink getUpdates cursor for a bot identity.
// The upsert is portable across the two supported dialects (ADR-026).
func (d *DB) SetClawCursor(ctx context.Context, botID, buf string) error {
	if botID == "" {
		return fmt.Errorf("set claw cursor: empty bot id")
	}
	_, err := d.ExecContext(ctx, d.Rebind(`
		INSERT INTO claw_cursors (bot_id, get_updates_buf, updated_at)
		VALUES (?,?,?)
		ON CONFLICT (bot_id) DO UPDATE SET
			get_updates_buf = excluded.get_updates_buf,
			updated_at = excluded.updated_at`),
		botID, buf, nowMS())
	if err != nil {
		return fmt.Errorf("set claw cursor: %w", err)
	}
	return nil
}
