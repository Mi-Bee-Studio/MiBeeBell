package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func nowMS() int64 { return time.Now().UnixMilli() }

const eventColumns = `id, source, source_ref, type, severity, title, body, tags_json,
	dedup_key, dedup_count, snapshot_url, node, fired_at, resolved_at, raw_json, created_at`

// InsertEvent stores a normalized event.
func (d *DB) InsertEvent(ctx context.Context, ev *bellapi.Event) error {
	tags, err := json.Marshal(tagsOrEmpty(ev.Tags))
	if err != nil {
		return fmt.Errorf("marshal tags: %w", err)
	}
	var resolved any // nil = not resolved
	if ev.ResolvedAt != nil {
		resolved = ev.ResolvedAt.UnixMilli()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now()
	}
	if ev.DedupCount <= 0 {
		ev.DedupCount = 1
	}
	_, err = d.ExecContext(ctx, d.Rebind(`INSERT INTO events (`+eventColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`),
		ev.ID, ev.Source, ev.SourceRef, ev.Type, ev.Severity, ev.Title, ev.Body, string(tags),
		ev.DedupKey, ev.DedupCount, ev.SnapshotURL, ev.Node,
		ev.FiredAt.UnixMilli(), resolved, ev.RawJSON, ev.CreatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}
	return nil
}

// LatestEventDedupCount returns the highest merged-occurrence count across a
// dedup key's stored events (the latest occurrence carries the running count;
// MAX is robust against timestamp ties). 0 when no event is stored.
func (d *DB) LatestEventDedupCount(ctx context.Context, dedupKey string) (int, error) {
	var n int
	if err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT COALESCE(MAX(dedup_count), 0) FROM events WHERE dedup_key = ?`), dedupKey).Scan(&n); err != nil {
		return 0, fmt.Errorf("latest dedup count: %w", err)
	}
	return n, nil
}

// EventFilter narrows ListEvents; zero value lists newest first.
type EventFilter struct {
	Since    int64 // created_at >= Since (unix ms); 0 = no bound
	Until    int64 // created_at < Until; 0 = no bound
	Source   string
	Type     string
	Severity string
	DedupKey string
	Limit    int // <=0 → 100
}

// ListEvents returns events matching f, newest first.
func (d *DB) ListEvents(ctx context.Context, f EventFilter) ([]bellapi.Event, error) {
	var where []string
	var args []any
	if f.Since > 0 {
		where = append(where, "created_at >= ?")
		args = append(args, f.Since)
	}
	if f.Until > 0 {
		where = append(where, "created_at < ?")
		args = append(args, f.Until)
	}
	if f.Source != "" {
		where = append(where, "source = ?")
		args = append(args, f.Source)
	}
	if f.Type != "" {
		where = append(where, "type = ?")
		args = append(args, f.Type)
	}
	if f.Severity != "" {
		where = append(where, "severity = ?")
		args = append(args, f.Severity)
	}
	if f.DedupKey != "" {
		where = append(where, "dedup_key = ?")
		args = append(args, f.DedupKey)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT ` + eventColumns + ` FROM events`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.QueryContext(ctx, d.Rebind(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []bellapi.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ev)
	}
	return out, rows.Err()
}

// GetEvent returns one event by id; a missing id wraps sql.ErrNoRows.
func (d *DB) GetEvent(ctx context.Context, id string) (*bellapi.Event, error) {
	return scanEvent(d.QueryRowContext(ctx, d.Rebind(`SELECT `+eventColumns+` FROM events WHERE id = ?`), id))
}

// DeleteEventsOlderThan removes events created before cutoff (retention job)
// and returns the number removed. Events a notification still points at
// stay until that notification is pruned (notifications reference events
// and are kept longer by default — a plain age cut failed the whole DELETE).
func (d *DB) DeleteEventsOlderThan(ctx context.Context, cutoffMS int64) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM events WHERE created_at < ?
		AND id NOT IN (SELECT event_id FROM notifications)`), cutoffMS)
	if err != nil {
		return 0, fmt.Errorf("delete old events: %w", err)
	}
	return res.RowsAffected()
}

func scanEvent(row interface{ Scan(...any) error }) (*bellapi.Event, error) {
	var (
		ev          bellapi.Event
		tagsJSON    string
		firedAtMS   int64
		resolvedAt  sql.NullInt64
		createdAtMS int64
	)
	err := row.Scan(&ev.ID, &ev.Source, &ev.SourceRef, &ev.Type, &ev.Severity,
		&ev.Title, &ev.Body, &tagsJSON, &ev.DedupKey, &ev.DedupCount,
		&ev.SnapshotURL, &ev.Node, &firedAtMS, &resolvedAt, &ev.RawJSON, &createdAtMS)
	if err != nil {
		return nil, fmt.Errorf("scan event: %w", err)
	}
	if tagsJSON != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &ev.Tags)
	}
	ev.FiredAt = time.UnixMilli(firedAtMS)
	if resolvedAt.Valid {
		t := time.UnixMilli(resolvedAt.Int64)
		ev.ResolvedAt = &t
	}
	ev.CreatedAt = time.UnixMilli(createdAtMS)
	return &ev, nil
}

func tagsOrEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
