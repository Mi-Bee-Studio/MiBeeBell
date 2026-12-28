package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// HeartbeatState is the persisted watch state of one monitored token,
// migration 005 (dead man's switch). A monitored ingest token
// (heartbeat_timeout_s > 0) must POST /api/ingest/heartbeat/{token} within
// its timeout. The watchdog owns the state machine; this repo only
// persists it:
//
//	ok      → (beat)     → ok      (no-op)
//	ok      → (timeout)  → alerted (watchdog raises exactly one event)
//	alerted → (beat)     → ok      (TouchHeartbeat reports recovered;
//	                                 the handler then publishes resolved)
type HeartbeatState string

const (
	// HeartbeatOK means within timeout (or no baseline yet).
	HeartbeatOK HeartbeatState = "ok"
	// HeartbeatAlerted means the timeout event fired and no beat recovered yet.
	HeartbeatAlerted HeartbeatState = "alerted"
	// HeartbeatLate means the expected beat window was missed but the grace
	// period (or missed-N tolerance) has not expired yet (#128).
	HeartbeatLate HeartbeatState = "late"
)

// HeartbeatWatch is one monitored token joined with its live state — the
// watchdog's scan unit. LastBeatMS = 0 means the token never beat: no
// baseline exists yet (the source may simply not be wired up), so the
// watchdog skips it rather than alerting on day one.
type HeartbeatWatch struct {
	TokenID     int64
	Source      string
	Name        string
	TimeoutS    int
	Schedule    string
	Timezone    string
	GraceS      int
	SourceRef   string
	MissedN     int
	LastBeatMS  int64
	State       HeartbeatState
	AlertedAtMS int64
}

// monitoredJoin is the scan query shared by the list/get pair.
func (d *DB) monitoredJoin(where string) string {
	return d.Rebind(`
		SELECT t.id, t.default_source, t.name, t.heartbeat_timeout_s,
		       t.heartbeat_schedule, t.heartbeat_timezone, t.heartbeat_grace_s, t.heartbeat_source_ref, t.heartbeat_missed_n,
		       COALESCE(h.last_beat_ms, 0), COALESCE(h.state, 'ok'), COALESCE(h.alerted_at_ms, 0)
		FROM ingest_tokens t
		LEFT JOIN heartbeat_state h ON h.token_id = t.id
		WHERE ` + where + `
		ORDER BY t.id`)
}

// ListHeartbeatMonitored returns every token with heartbeat_timeout_s > 0
// joined with its state row (missing state row = never beat).
func (d *DB) ListHeartbeatMonitored(ctx context.Context) ([]HeartbeatWatch, error) {
	rows, err := d.QueryContext(ctx, d.monitoredJoin(`(t.heartbeat_timeout_s > 0 OR t.heartbeat_schedule <> '')`))
	if err != nil {
		return nil, fmt.Errorf("list heartbeat monitored: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []HeartbeatWatch
	for rows.Next() {
		var w HeartbeatWatch
		var state string
		if err := rows.Scan(&w.TokenID, &w.Source, &w.Name, &w.TimeoutS, &w.Schedule, &w.Timezone, &w.GraceS, &w.SourceRef, &w.MissedN, &w.LastBeatMS, &state, &w.AlertedAtMS); err != nil {
			return nil, fmt.Errorf("scan heartbeat watch: %w", err)
		}
		w.State = HeartbeatState(state)
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetHeartbeatWatch returns one token's live watch row (nil = no such token).
func (d *DB) GetHeartbeatWatch(ctx context.Context, tokenID int64) (*HeartbeatWatch, error) {
	row := d.QueryRowContext(ctx, d.monitoredJoin(`t.id = ?`), tokenID)
	var w HeartbeatWatch
	var state string
	if err := row.Scan(&w.TokenID, &w.Source, &w.Name, &w.TimeoutS, &w.Schedule, &w.Timezone, &w.GraceS, &w.SourceRef, &w.MissedN, &w.LastBeatMS, &state, &w.AlertedAtMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get heartbeat watch: %w", err)
	}
	w.State = HeartbeatState(state)
	return &w, nil
}

// TouchHeartbeat records a beat (state → ok) and reports whether this beat
// RECOVERED a previously alerted watch. The recovery claim is a single
// conditional UPDATE (alerted → ok): concurrent beats of a recovering
// source race on it and exactly one wins, so one outage publishes exactly
// one resolved event — resolves bypass the dedup gate, so a duplicate
// would reach the channels as a second "recovered" message.
func (d *DB) TouchHeartbeat(ctx context.Context, tokenID int64) (recovered bool, err error) {
	now := nowMS()
	res, err := d.ExecContext(ctx, d.Rebind(`
		UPDATE heartbeat_state SET last_beat_ms = ?, state = 'ok', alerted_at_ms = 0
		WHERE token_id = ? AND state = 'alerted'`), now, tokenID)
	if err != nil {
		return false, fmt.Errorf("touch heartbeat recovery claim: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("touch heartbeat recovery claim: %w", err)
	}
	if n == 1 {
		return true, nil
	}
	// late → ok is a normal beat (no timeout event fired, no resolved event).
	if _, lerr := d.ExecContext(ctx, d.Rebind(`
		UPDATE heartbeat_state SET last_beat_ms = ?, state = 'ok', alerted_at_ms = 0
		WHERE token_id = ? AND state = 'late'`), now, tokenID); lerr != nil {
		return false, fmt.Errorf("touch heartbeat late clear: %w", lerr)
	}

	_, err = d.ExecContext(ctx, d.Rebind(`
		INSERT INTO heartbeat_state (token_id, last_beat_ms, state, alerted_at_ms)
		VALUES (?, ?, 'ok', 0)
		ON CONFLICT(token_id) DO UPDATE SET
			last_beat_ms = excluded.last_beat_ms,
			state = 'ok',
			alerted_at_ms = 0`),
		tokenID, now)
	if err != nil {
		return false, fmt.Errorf("touch heartbeat: %w", err)
	}
	return false, nil
}

// SetHeartbeatState flips the watchdog state (ok → alerted) and stamps
// alerted_at when raising. The insert arm's last_beat_ms = 0 only applies
// to rows that never beat (the watchdog never alerts those, defensive).
func (d *DB) SetHeartbeatState(ctx context.Context, tokenID int64, state HeartbeatState) error {
	var alertedAt int64
	if state == HeartbeatAlerted {
		alertedAt = nowMS()
	}
	_, err := d.ExecContext(ctx, d.Rebind(`
		INSERT INTO heartbeat_state (token_id, last_beat_ms, state, alerted_at_ms)
		VALUES (?, 0, ?, ?)
		ON CONFLICT(token_id) DO UPDATE SET state = excluded.state, alerted_at_ms = excluded.alerted_at_ms`),
		tokenID, string(state), alertedAt)
	if err != nil {
		return fmt.Errorf("set heartbeat state: %w", err)
	}
	return nil
}

// deleteHeartbeatState removes the state row when its token is deleted
// (called from DeleteIngestToken — no zombie heartbeats).
func (d *DB) deleteHeartbeatState(ctx context.Context, tokenID int64) error {
	_, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM heartbeat_state WHERE token_id = ?`), tokenID)
	if err != nil {
		return fmt.Errorf("delete heartbeat state: %w", err)
	}
	return nil
}

// BeatAge is a convenience for display/logging: seconds since last beat
// (negative for never-beat rows, callers gate on LastBeatMS > 0 first).
func (w HeartbeatWatch) BeatAge(now time.Time) int64 {
	if w.LastBeatMS == 0 {
		return -1
	}
	return (now.UnixMilli() - w.LastBeatMS) / 1000
}
