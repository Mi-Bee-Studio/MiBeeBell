package store

import (
	"context"
	"fmt"
)

// OverviewStats is the authoritative counter set for the UI's summary cards
// and navigation badge. Unlike window-limited browser counts, these queries
// cover the entire retained tables so a card never undercounts when more than
// the loaded notification page exists.
type OverviewStats struct {
	NotificationsTotal    int64 `json:"notifications_total"`
	NotificationsToday    int64 `json:"notifications_today"`
	NotificationsUnread   int64 `json:"notifications_unread"`
	NotificationsCritical int64 `json:"notifications_critical_today"`
	ActiveSilences        int64 `json:"active_silences"`
	IngestTokens          int64 `json:"ingest_tokens"`
	ConfiguredSources     int64 `json:"configured_sources"`
	Rules                 int64 `json:"rules"`
	Channels              int64 `json:"channels"`
}

// Overview computes the UI summary counters from the DB.
// dayStartMS is the caller's local midnight in unix ms (0 disables the
// "today" boundary); nowMS is the current unix ms for silence expiry.
// Only ANSI SQL + ? placeholders (ADR-026).
func (d *DB) Overview(ctx context.Context, dayStartMS, nowMS int64) (OverviewStats, error) {
	var st OverviewStats
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT COUNT(1),
		        COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN read_at IS NULL THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN created_at >= ? AND severity = 'critical' AND resolved = 0 THEN 1 ELSE 0 END), 0)
		 FROM notifications`), dayStartMS, dayStartMS).
		Scan(&st.NotificationsTotal, &st.NotificationsToday, &st.NotificationsUnread, &st.NotificationsCritical)
	if err != nil {
		return st, fmt.Errorf("overview notifications: %w", err)
	}
	if err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT COUNT(1) FROM silences WHERE ends_at > ?`), nowMS).Scan(&st.ActiveSilences); err != nil {
		return st, fmt.Errorf("overview silences: %w", err)
	}
	if err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT COUNT(1), COUNT(DISTINCT CASE WHEN default_source = '' THEN 'custom' ELSE default_source END)
		 FROM ingest_tokens`)).Scan(&st.IngestTokens, &st.ConfiguredSources); err != nil {
		return st, fmt.Errorf("overview ingest tokens: %w", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM rules`).Scan(&st.Rules); err != nil {
		return st, fmt.Errorf("overview rules: %w", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM channels`).Scan(&st.Channels); err != nil {
		return st, fmt.Errorf("overview channels: %w", err)
	}
	return st, nil
}

// MarkAllNotificationsRead marks every unread notification read and
// returns how many rows changed, so the UI's "mark all read" action agrees
// with the authoritative unread counter even when most rows are off-page.
func (d *DB) MarkAllNotificationsRead(ctx context.Context) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE notifications SET read_at = ? WHERE read_at IS NULL`), nowMS())
	if err != nil {
		return 0, fmt.Errorf("mark all notifications read: %w", err)
	}
	return res.RowsAffected()
}

// SourceRuleCount is one source → rule traffic bucket from the retained
// notification rows.
type SourceRuleCount struct {
	Source string `json:"source"`
	RuleID int64  `json:"rule_id"`
	Count  int64  `json:"count"`
}

// FlowStats is the DB-backed traffic model for the data-flow graph: counts
// come from every retained notification, not from a truncated API page.
type FlowStats struct {
	Sources map[string]int64  `json:"sources"`
	Rules   map[int64]int64   `json:"rules"`
	Edges   []SourceRuleCount `json:"edges"`
}

// FlowStats aggregates notification counts by source, by rule, and per
// source→rule edge. ANSI SQL + Rebind (ADR-026).
func (d *DB) FlowStats(ctx context.Context) (FlowStats, error) {
	st := FlowStats{Sources: map[string]int64{}, Rules: map[int64]int64{}, Edges: []SourceRuleCount{}}
	rows, err := d.QueryContext(ctx, `SELECT source, COUNT(1) FROM notifications GROUP BY source`)
	if err != nil {
		return st, fmt.Errorf("flow sources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var src string
		var n int64
		if err := rows.Scan(&src, &n); err != nil {
			return st, fmt.Errorf("scan flow source: %w", err)
		}
		st.Sources[src] = n
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := rows.Close(); err != nil {
		return st, err
	}

	rows, err = d.QueryContext(ctx, `SELECT rule_id, COUNT(1) FROM notifications WHERE rule_id > 0 GROUP BY rule_id`)
	if err != nil {
		return st, fmt.Errorf("flow rules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rid, n int64
		if err := rows.Scan(&rid, &n); err != nil {
			return st, fmt.Errorf("scan flow rule: %w", err)
		}
		st.Rules[rid] = n
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := rows.Close(); err != nil {
		return st, err
	}

	rows, err = d.QueryContext(ctx, `SELECT source, rule_id, COUNT(1)
		 FROM notifications WHERE rule_id > 0 GROUP BY source, rule_id`)
	if err != nil {
		return st, fmt.Errorf("flow edges: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e SourceRuleCount
		if err := rows.Scan(&e.Source, &e.RuleID, &e.Count); err != nil {
			return st, fmt.Errorf("scan flow edge: %w", err)
		}
		st.Edges = append(st.Edges, e)
	}
	return st, rows.Err()
}
