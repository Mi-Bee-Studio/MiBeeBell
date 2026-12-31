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
		`SELECT COUNT(1) FROM silences WHERE cron_expr <> '' OR ends_at > ?`), nowMS).Scan(&st.ActiveSilences); err != nil {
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
// PrunedSources reports how many distinct sources were folded away by the
// activity window (no traffic within the window): they stay in history and
// under retention, they just stop cluttering the graph's source tier.
type FlowStats struct {
	Sources       map[string]int64  `json:"sources"`
	Rules         map[int64]int64   `json:"rules"`
	Edges         []SourceRuleCount `json:"edges"`
	PrunedSources int64             `json:"pruned_sources"`
}

// FlowStats aggregates notification counts by source, by rule, and per
// source→rule edge. windowDays > 0 folds sources whose newest retained
// notification is older than the window (their edges drop out and the rule
// counts re-aggregate from the kept edges, so the graph stays internally
// consistent); 0 keeps everything. Configured ingress entries are a
// frontend concern (token list) and are unaffected here. The fold reads
// MAX(created_at) per source — no row is deleted. ANSI SQL + Rebind
// (ADR-026).
func (d *DB) FlowStats(ctx context.Context, windowDays, nowMS int64) (FlowStats, error) {
	st := FlowStats{Sources: map[string]int64{}, Rules: map[int64]int64{}, Edges: []SourceRuleCount{}}
	type srcAgg struct {
		n    int64
		last int64
	}
	srcs := map[string]srcAgg{}
	// Each query owns its rows locally: reusing one `rows` variable with a
	// deferred Close panics when the second QueryContext fails and leaves the
	// deferred call closing a nil *sql.Rows (and a canceled dashboard fetch is
	// enough to hit it).
	if err := func() (err error) {
		rows, err := d.QueryContext(ctx, `SELECT source, COUNT(1), MAX(created_at) FROM notifications GROUP BY source`)
		if err != nil {
			return fmt.Errorf("flow sources: %w", err)
		}
		defer func() {
			if cerr := rows.Close(); err == nil && cerr != nil {
				err = cerr
			}
		}()
		for rows.Next() {
			var src string
			var a srcAgg
			if err := rows.Scan(&src, &a.n, &a.last); err != nil {
				return fmt.Errorf("scan flow source: %w", err)
			}
			srcs[src] = a
		}
		return rows.Err()
	}(); err != nil {
		return st, err
	}

	type edgeKey struct {
		src  string
		rule int64
	}
	kept := map[edgeKey]int64{}
	if err := func() (err error) {
		rows, err := d.QueryContext(ctx, `SELECT source, rule_id, COUNT(1)
			 FROM notifications WHERE rule_id > 0 GROUP BY source, rule_id`)
		if err != nil {
			return fmt.Errorf("flow edges: %w", err)
		}
		defer func() {
			if cerr := rows.Close(); err == nil && cerr != nil {
				err = cerr
			}
		}()
		for rows.Next() {
			var src string
			var rid, n int64
			if err := rows.Scan(&src, &rid, &n); err != nil {
				return fmt.Errorf("scan flow edge: %w", err)
			}
			kept[edgeKey{src, rid}] = n
		}
		return rows.Err()
	}(); err != nil {
		return st, err
	}

	// rule totals fold from the (possibly window-filtered) edges — the same
	// rows the edge counts sum over, so nodes and edges can never disagree
	keepAll := windowDays <= 0
	since := nowMS - windowDays*86_400_000
	active := func(src string) bool {
		if keepAll {
			return true
		}
		a, ok := srcs[src]
		return ok && a.last >= since
	}
	for src, a := range srcs {
		if keepAll || a.last >= since {
			st.Sources[src] = a.n
		} else {
			st.PrunedSources++
		}
	}
	for k, n := range kept {
		if !active(k.src) {
			continue
		}
		st.Edges = append(st.Edges, SourceRuleCount{Source: k.src, RuleID: k.rule, Count: n})
		st.Rules[k.rule] += n
	}
	return st, nil
}
