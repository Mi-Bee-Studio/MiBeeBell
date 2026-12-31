package store

import (
	"context"
	"fmt"
)

// CountChannelSentSince counts the distinct notifications successfully
// delivered to a channel since sinceMS (unix ms) -- the read side of the
// per-channel daily budget (docs/channels.md, dispatch responsibilities:
// paid channels trip on daily_budget_events). Failed attempts do not burn
// budget; retries of the same notification count once. ANSI SQL + rebind
// (ADR-026).
func (d *DB) CountChannelSentSince(ctx context.Context, channel string, sinceMS int64) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT COUNT(DISTINCT notification_id) FROM deliveries
		 WHERE channel_name = ? AND status = 'sent' AND created_at >= ?`),
		channel, sinceMS).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count channel sent: %w", err)
	}
	return n, nil
}
