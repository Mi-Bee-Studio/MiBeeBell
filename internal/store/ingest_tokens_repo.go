package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// IngestToken is one webhook ingest credential (ADR-034): external systems
// /hook/{token}; default_source tags the resulting events.
// Tokens live in the DB (web-managed, hot-reload); the yaml list only seeds
// this table on first boot.
type IngestToken struct {
	ID            int64
	Name          string
	Token         string
	DefaultSource string
	// BotSecret verifies platform signatures on the compat robot routes
	// (#86): feishu X-Lark-Signature / dingtalk timestamp+sign; wecom-bot
	// has none and ignores it. Plaintext like the token column itself; the
	// management API returns only a has_bot_secret boolean.
	BotSecret string
	// Protocols lists the protocols the universal /hook/{token} entry
	// accepts for this credential (migration 014): webhook (the MiBee
	// internal envelope), alertmanager, grafana, pagerduty, simple, bark,
	// feishu, wecom, dingtalk. Stored as a JSON array and always explicit:
	// an empty set accepts nothing (fail-closed; there is no "all" default).
	Protocols []string
	// HeartbeatTimeoutS > 0 enables the dead man's switch on this token:
	// the source must POST /api/ingest/heartbeat/{token} within this many
	// seconds or the watchdog raises heartbeat.timeout (migration 005).
	HeartbeatTimeoutS int
	// HeartbeatSchedule (#128): "" (legacy interval via HeartbeatTimeoutS),
	// "interval:<dur>", "cron:<5-field>", "oncalendar:<systemd spec>".
	HeartbeatSchedule  string
	HeartbeatTimezone  string
	HeartbeatGraceS    int
	HeartbeatSourceRef string
	HeartbeatMissedN   int
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// HeartbeatConfig groups the heartbeat columns for token writes.
type HeartbeatConfig struct {
	TimeoutS  int
	Schedule  string
	Timezone  string
	GraceS    int
	SourceRef string
	MissedN   int
}

// encodeProtocols serializes the protocol set for the protocols column.
func encodeProtocols(protocols []string) string {
	if len(protocols) == 0 {
		return "[]"
	}
	b, err := json.Marshal(protocols)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// decodeProtocols parses the protocols column; a zero/corrupt value
// decodes to nil (empty set) — the ingest layer fails closed and accepts no
// protocol for such a row.
func decodeProtocols(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// CountIngestTokens supports first-boot seeding.
func (d *DB) CountIngestTokens(ctx context.Context) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM ingest_tokens`).Scan(&n)
	return n, err
}

// ListIngestTokens returns all tokens ordered by id (creation order).
func (d *DB) ListIngestTokens(ctx context.Context) ([]IngestToken, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT id, name, token, default_source, bot_secret, protocols, heartbeat_timeout_s, heartbeat_schedule, heartbeat_timezone, heartbeat_grace_s, heartbeat_source_ref, heartbeat_missed_n, created_at, updated_at FROM ingest_tokens ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("list ingest tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []IngestToken
	for rows.Next() {
		var t IngestToken
		var protocols string
		var created, updated int64
		if err := rows.Scan(&t.ID, &t.Name, &t.Token, &t.DefaultSource, &t.BotSecret, &protocols, &t.HeartbeatTimeoutS, &t.HeartbeatSchedule, &t.HeartbeatTimezone, &t.HeartbeatGraceS, &t.HeartbeatSourceRef, &t.HeartbeatMissedN, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan ingest token: %w", err)
		}
		t.Protocols = decodeProtocols(protocols)
		t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// InsertIngestToken stores a new token (conflicts on a duplicate token value).
func (d *DB) InsertIngestToken(ctx context.Context, t *IngestToken) error {
	now := nowMS()
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO ingest_tokens
		(name, token, default_source, bot_secret, protocols, heartbeat_timeout_s, heartbeat_schedule, heartbeat_timezone, heartbeat_grace_s, heartbeat_source_ref, heartbeat_missed_n, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`),
		t.Name, t.Token, t.DefaultSource, t.BotSecret, encodeProtocols(t.Protocols), t.HeartbeatTimeoutS, t.HeartbeatSchedule, t.HeartbeatTimezone, t.HeartbeatGraceS, t.HeartbeatSourceRef, normMissed(t.HeartbeatMissedN), now, now).Scan(&t.ID)
	if t.HeartbeatMissedN <= 0 {
		t.HeartbeatMissedN = 1
	}
	if err != nil {
		return fmt.Errorf("insert ingest token: %w", err)
	}
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(now), time.UnixMilli(now)
	return nil
}

// UpdateIngestToken changes the editable metadata (name, default source,
// bot secret, protocol set, heartbeat timeout); the token value itself is
// immutable — rotate by delete + re-create.
func (d *DB) UpdateIngestToken(ctx context.Context, id int64, name, defaultSource, botSecret string, protocols []string, hb HeartbeatConfig) error {
	res, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE ingest_tokens SET name = ?, default_source = ?, bot_secret = ?, protocols = ?, heartbeat_timeout_s = ?, heartbeat_schedule = ?, heartbeat_timezone = ?, heartbeat_grace_s = ?, heartbeat_source_ref = ?, heartbeat_missed_n = ?, updated_at = ? WHERE id = ?`),
		name, defaultSource, botSecret, encodeProtocols(protocols), hb.TimeoutS, hb.Schedule, hb.Timezone, hb.GraceS, hb.SourceRef, normMissed(hb.MissedN), nowMS(), id)
	if err != nil {
		return fmt.Errorf("update ingest token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("update ingest token: id %d not found", id)
	}
	return nil
}

// GetIngestToken fetches one row by id.
func (d *DB) GetIngestToken(ctx context.Context, id int64) (*IngestToken, error) {
	row := d.QueryRowContext(ctx, d.Rebind(
		`SELECT id, name, token, default_source, bot_secret, protocols, heartbeat_timeout_s, heartbeat_schedule, heartbeat_timezone, heartbeat_grace_s, heartbeat_source_ref, heartbeat_missed_n, created_at, updated_at FROM ingest_tokens WHERE id = ?`), id)
	var t IngestToken
	var protocols string
	var created, updated int64
	if err := row.Scan(&t.ID, &t.Name, &t.Token, &t.DefaultSource, &t.BotSecret, &protocols, &t.HeartbeatTimeoutS, &t.HeartbeatSchedule, &t.HeartbeatTimezone, &t.HeartbeatGraceS, &t.HeartbeatSourceRef, &t.HeartbeatMissedN, &created, &updated); err != nil {
		return nil, fmt.Errorf("get ingest token: %w", err)
	}
	t.Protocols = decodeProtocols(protocols)
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return &t, nil
}

// GetIngestTokenByValue resolves a token credential to its row (heartbeat
// beat path; indexed by the UNIQUE token column).
func (d *DB) GetIngestTokenByValue(ctx context.Context, tokenValue string) (*IngestToken, error) {
	row := d.QueryRowContext(ctx, d.Rebind(
		`SELECT id, name, token, default_source, bot_secret, protocols, heartbeat_timeout_s, heartbeat_schedule, heartbeat_timezone, heartbeat_grace_s, heartbeat_source_ref, heartbeat_missed_n, created_at, updated_at FROM ingest_tokens WHERE token = ?`), tokenValue)
	var t IngestToken
	var protocols string
	var created, updated int64
	if err := row.Scan(&t.ID, &t.Name, &t.Token, &t.DefaultSource, &t.BotSecret, &protocols, &t.HeartbeatTimeoutS, &t.HeartbeatSchedule, &t.HeartbeatTimezone, &t.HeartbeatGraceS, &t.HeartbeatSourceRef, &t.HeartbeatMissedN, &created, &updated); err != nil {
		return nil, fmt.Errorf("get ingest token by value: %w", err)
	}
	t.Protocols = decodeProtocols(protocols)
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return &t, nil
}

// DeleteIngestToken removes one token (the running registry drops it hot)
// together with its heartbeat watch state.
func (d *DB) DeleteIngestToken(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM ingest_tokens WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete ingest token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("delete ingest token: id %d not found", id)
	}
	if err := d.deleteHeartbeatState(ctx, id); err != nil {
		return err
	}
	return nil
}

func normMissed(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}
