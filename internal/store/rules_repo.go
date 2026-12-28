package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
)

// Notification is the person-facing record produced by the pipeline
// (one per event or merged cluster that passes all gates).
type Notification struct {
	ID          string
	EventID     string
	RuleID      int64
	Severity    string
	Title       string
	Body        string
	Lang        string
	Escalated   bool
	CreatedAt   time.Time
	SnapshotURL string
	Source      string
	SourceRef   string
	ReadAt      *time.Time
	// Resolved marks a recovery notification (its event carries resolved_at):
	// channels render it as resolved, incident channels close instead of
	// re-trigger, and alert counts (UI stats, daily digest) leave it out.
	Resolved bool
	// AIStatus carries the ADR-032 degradation annotation ("name:reason,…")
	// when any analyzer degraded while this notification was built; empty =
	// fully healthy enrichment. TraceID links the notification to its OTel
	// pipeline trace (ADR-033).
	AIStatus string
	TraceID  string
}

// Silence is a maintenance window; Match uses the rule selector syntax.
type Silence struct {
	ID        int64
	Match     rule.Match
	StartsAt  time.Time
	EndsAt    time.Time
	CronExpr  string // "HH:MM-HH:MM" daily window (v0.1)
	CreatedBy string
	Comment   string
	CreatedAt time.Time
	// Federated marks a silence created with the cross-site flag
	// (federation M1): the aggregator pushes it to its configured member
	// sites, and deleting the row propagates the deletion.
	Federated bool
}

// Escalation is the persisted upgrade timer (survives restarts, ADR-019).
type Escalation struct {
	ID             int64
	NotificationID string
	DedupKey       string
	DueAt          time.Time
	Fired          bool
	Cancelled      bool
}

// Channel is a notification channel config row. With a cipher installed
// (SetCrypto, ADR-030) the store encrypts credential fields in ConfigJSON
// on write and decrypts them on read; without one it is plaintext passthrough.
type Channel struct {
	ID           int64
	Name         string
	Type         string
	ConfigJSON   string
	Proxy        string
	Enabled      bool
	HealthStatus string
	// Mode is the v0.3 channel mode: broadcast (rules / digest / health
	// checks / escalation broadcast destinations; recipient fields are
	// required at creation) or template (per-person subscription destination
	// template only; recipient fields may be empty and are supplied by each
	// subscriber's Overrides). Empty on read = broadcast.
	Mode string
}

// Channel modes (v0.3, #111).
const (
	ChannelModeBroadcast = "broadcast"
	ChannelModeTemplate  = "template"
)

// EffectiveMode normalizes a stored/request mode; unknown/empty reads as
// broadcast (API validation rejects anything else on write).
func (c Channel) EffectiveMode() string {
	if c.Mode == ChannelModeTemplate {
		return ChannelModeTemplate
	}
	return ChannelModeBroadcast
}

// ── rules ──────────────────────────────────────────────────────────────

const ruleColumns = `id, name, match_json, channels, cooldown_seconds, dedup_seconds,
	escalate_after_seconds, escalate_to, persist_filter, notify_resolved, enabled, priority, last_triggered_at`

func scanRule(row interface{ Scan(...any) error }) (*rule.Rule, error) {
	var (
		r         rule.Rule
		matchJSON string
		channels  string
		escalate  sql.NullString
		last      sql.NullInt64
	)
	err := row.Scan(&r.ID, &r.Name, &matchJSON, &channels, &r.CooldownSeconds, &r.DedupSeconds,
		&r.EscalateAfterSeconds, &escalate, &r.PersistFilter, &r.NotifyResolved, &r.Enabled,
		&r.Priority, &last)
	if err != nil {
		return nil, fmt.Errorf("scan rule: %w", err)
	}
	if err := json.Unmarshal([]byte(matchJSON), &r.Match); err != nil {
		return nil, fmt.Errorf("rule %s match_json: %w", r.Name, err)
	}
	if err := json.Unmarshal([]byte(channels), &r.Channels); err != nil {
		return nil, fmt.Errorf("rule %s channels: %w", r.Name, err)
	}
	if escalate.Valid && escalate.String != "" {
		if err := json.Unmarshal([]byte(escalate.String), &r.EscalateTo); err != nil {
			return nil, fmt.Errorf("rule %s escalate_to: %w", r.Name, err)
		}
	}
	return &r, nil
}

// ListRules returns all rules ordered by priority then id.
func (d *DB) ListRules(ctx context.Context) ([]rule.Rule, error) {
	rows, err := d.QueryContext(ctx, d.Rebind(
		`SELECT `+ruleColumns+` FROM rules ORDER BY priority ASC, id ASC`))
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []rule.Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// InsertRule persists r (ID assigned by the database via RETURNING, ADR-026).
func (d *DB) InsertRule(ctx context.Context, r *rule.Rule) error {
	matchJSON, _ := json.Marshal(r.Match)
	channels, _ := json.Marshal(nonNil(r.Channels))
	escalate := any(nil)
	if len(r.EscalateTo) > 0 {
		b, _ := json.Marshal(r.EscalateTo)
		escalate = string(b)
	}
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO rules
		(name, match_json, channels, cooldown_seconds, dedup_seconds, escalate_after_seconds,
		 escalate_to, persist_filter, notify_resolved, enabled, priority, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`),
		r.Name, string(matchJSON), string(channels), nz(r.CooldownSeconds, 300), nz(r.DedupSeconds, 60),
		r.EscalateAfterSeconds, escalate, nz(r.PersistFilter, 1), b2i(r.NotifyResolved), b2i(r.Enabled),
		nz(r.Priority, 100), nowMS(), nowMS()).Scan(&r.ID)
	if err != nil {
		return fmt.Errorf("insert rule: %w", err)
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// CountRules reports the number of stored rules (seed emptiness check).
func (d *DB) CountRules(ctx context.Context) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, `SELECT COUNT(1) FROM rules`).Scan(&n)
	return n, err
}

// UpdateRuleLastTriggered persists the cooldown anchor (survives restarts).
func (d *DB) UpdateRuleLastTriggered(ctx context.Context, id int64, at time.Time) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE rules SET last_triggered_at = ?, updated_at = ? WHERE id = ?`),
		at.UnixMilli(), nowMS(), id)
	if err != nil {
		return fmt.Errorf("update rule last_triggered: %w", err)
	}
	return nil
}

// RuleLastTriggered reads the cooldown anchor (0 when never triggered).
func (d *DB) RuleLastTriggered(ctx context.Context, id int64) (time.Time, error) {
	var ms sql.NullInt64
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT last_triggered_at FROM rules WHERE id = ?`), id).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read rule last_triggered: %w", err)
	}
	if !ms.Valid {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms.Int64), nil
}

func nz(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
