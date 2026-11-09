package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GetMeta returns the value stored under key. The second result reports
// whether the key exists; a missing key is not an error.
func (d *DB) GetMeta(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := d.QueryRowContext(ctx, d.Rebind(`SELECT value FROM meta WHERE key = ?`), key).Scan(&val)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("get meta %q: %w", key, err)
	}
	return val, true, nil
}

// SetMeta upserts a metadata entry.
func (d *DB) SetMeta(ctx context.Context, key, value string) error {
	if _, err := d.ExecContext(ctx, d.Rebind(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`),
		key, value); err != nil {
		return fmt.Errorf("set meta %q: %w", key, err)
	}
	return nil
}
