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

// InhibitionRule is an explicit causal suppression rule (#130): while an
// event from source_match matching triggers_on is active, events matching
// suppress_match from the same source are dropped and audited.
type InhibitionRule struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	SourceMatch   rule.Match `json:"source_match"`
	TriggersOn    rule.Match `json:"triggers_on"`
	SuppressMatch rule.Match `json:"suppress_match"`
	ExpiresAfterS int        `json:"expires_after_s"`
	Enabled       bool       `json:"enabled"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// InhibitionState is one active trigger window keyed by rule × source.
type InhibitionState struct {
	RuleID          int64  `json:"rule_id"`
	Source          string `json:"source"`
	TriggerDedupKey string `json:"trigger_dedup_key"`
	ActivatedAt     int64  `json:"activated_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

// InhibitionAudit records one suppressed event (events stay in events too).
type InhibitionAudit struct {
	ID                 int64  `json:"id"`
	RuleID             int64  `json:"rule_id"`
	RuleName           string `json:"rule_name"`
	Source             string `json:"source"`
	TriggerDedupKey    string `json:"trigger_dedup_key"`
	SuppressedEventID  string `json:"suppressed_event_id"`
	SuppressedDedupKey string `json:"suppressed_dedup_key"`
	Reason             string `json:"reason"`
	CreatedAt          int64  `json:"created_at"`
}

// MuteInterval is a named time window (#130): daily HH:MM-HH:MM in a
// timezone with optional exception dates (YYYY-MM-DD), reusable from
// silences (`@name`) and subscription quiet hours.
type MuteInterval struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	CronExpr   string    `json:"cron_expr"`
	Timezone   string    `json:"timezone"`
	Exceptions []string  `json:"exceptions"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ListInhibitionRules returns all explicit inhibition rules.
func (d *DB) ListInhibitionRules(ctx context.Context) ([]InhibitionRule, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, name, source_match_json, triggers_on_json, suppress_match_json, expires_after_s, enabled, created_at, updated_at FROM inhibition_rules ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list inhibition rules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []InhibitionRule
	for rows.Next() {
		var r InhibitionRule
		var sm, tm, pm string
		var en int
		var created, updated int64
		if err := rows.Scan(&r.ID, &r.Name, &sm, &tm, &pm, &r.ExpiresAfterS, &en, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan inhibition rule: %w", err)
		}
		if err := json.Unmarshal([]byte(sm), &r.SourceMatch); err != nil {
			return nil, fmt.Errorf("inhibition %s source_match: %w", r.Name, err)
		}
		if err := json.Unmarshal([]byte(tm), &r.TriggersOn); err != nil {
			return nil, fmt.Errorf("inhibition %s triggers_on: %w", r.Name, err)
		}
		if err := json.Unmarshal([]byte(pm), &r.SuppressMatch); err != nil {
			return nil, fmt.Errorf("inhibition %s suppress_match: %w", r.Name, err)
		}
		r.Enabled = en != 0
		r.CreatedAt, r.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetInhibitionRule fetches one inhibition rule by id.
func (d *DB) GetInhibitionRule(ctx context.Context, id int64) (*InhibitionRule, error) {
	all, err := d.ListInhibitionRules(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

// InsertInhibitionRule persists a new inhibition rule.
func (d *DB) InsertInhibitionRule(ctx context.Context, r *InhibitionRule) error {
	sm, _ := json.Marshal(r.SourceMatch)
	tm, _ := json.Marshal(r.TriggersOn)
	pm, _ := json.Marshal(r.SuppressMatch)
	now := nowMS()
	if r.ExpiresAfterS <= 0 {
		r.ExpiresAfterS = 3600
	}
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO inhibition_rules
		(name, source_match_json, triggers_on_json, suppress_match_json, expires_after_s, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?) RETURNING id`),
		r.Name, string(sm), string(tm), string(pm), r.ExpiresAfterS, b2i(r.Enabled), now, now).Scan(&r.ID)
	if err != nil {
		return fmt.Errorf("insert inhibition rule: %w", err)
	}
	r.CreatedAt, r.UpdatedAt = time.UnixMilli(now), time.UnixMilli(now)
	return nil
}

// UpdateInhibitionRule updates an existing inhibition rule.
func (d *DB) UpdateInhibitionRule(ctx context.Context, r *InhibitionRule) error {
	sm, _ := json.Marshal(r.SourceMatch)
	tm, _ := json.Marshal(r.TriggersOn)
	pm, _ := json.Marshal(r.SuppressMatch)
	res, err := d.ExecContext(ctx, d.Rebind(`UPDATE inhibition_rules SET name = ?, source_match_json = ?, triggers_on_json = ?, suppress_match_json = ?, expires_after_s = ?, enabled = ?, updated_at = ? WHERE id = ?`),
		r.Name, string(sm), string(tm), string(pm), r.ExpiresAfterS, b2i(r.Enabled), nowMS(), r.ID)
	if err != nil {
		return fmt.Errorf("update inhibition rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteInhibitionRule drops a rule and its active state windows.
func (d *DB) DeleteInhibitionRule(ctx context.Context, id int64) error {
	_, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM inhibition_state WHERE rule_id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete inhibition state: %w", err)
	}
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM inhibition_rules WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete inhibition rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpsertInhibitionState arms (or refreshes) a rule's active suppression window.
func (d *DB) UpsertInhibitionState(ctx context.Context, s InhibitionState) error {
	_, err := d.ExecContext(ctx, d.Rebind(`INSERT INTO inhibition_state (rule_id, source, trigger_dedup_key, activated_at, expires_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(rule_id, source) DO UPDATE SET trigger_dedup_key = excluded.trigger_dedup_key, activated_at = excluded.activated_at, expires_at = excluded.expires_at`),
		s.RuleID, s.Source, s.TriggerDedupKey, s.ActivatedAt, s.ExpiresAt)
	if err != nil {
		return fmt.Errorf("upsert inhibition state: %w", err)
	}
	return nil
}

// ActiveInhibition returns the live state for rule × source, or nil.
func (d *DB) ActiveInhibition(ctx context.Context, ruleID int64, source string, nowMS int64) (*InhibitionState, error) {
	var st InhibitionState
	err := d.QueryRowContext(ctx, d.Rebind(`SELECT rule_id, source, trigger_dedup_key, activated_at, expires_at FROM inhibition_state WHERE rule_id = ? AND source = ? AND expires_at > ?`),
		ruleID, source, nowMS).Scan(&st.RuleID, &st.Source, &st.TriggerDedupKey, &st.ActivatedAt, &st.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("active inhibition: %w", err)
	}
	return &st, nil
}

// ClearInhibitionByTrigger cancels windows opened by a recovered trigger.
func (d *DB) ClearInhibitionByTrigger(ctx context.Context, source, dedupKey string) error {
	_, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM inhibition_state WHERE source = ? AND trigger_dedup_key = ?`), source, dedupKey)
	if err != nil {
		return fmt.Errorf("clear inhibition trigger: %w", err)
	}
	return nil
}

// InsertInhibitionAudit records one suppressed event.
func (d *DB) InsertInhibitionAudit(ctx context.Context, a InhibitionAudit) error {
	if a.CreatedAt == 0 {
		a.CreatedAt = nowMS()
	}
	_, err := d.ExecContext(ctx, d.Rebind(`INSERT INTO inhibition_audit (rule_id, rule_name, source, trigger_dedup_key, suppressed_event_id, suppressed_dedup_key, reason, created_at) VALUES (?,?,?,?,?,?,?,?)`),
		a.RuleID, a.RuleName, a.Source, a.TriggerDedupKey, a.SuppressedEventID, a.SuppressedDedupKey, a.Reason, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert inhibition audit: %w", err)
	}
	return nil
}

// ListInhibitionAudit returns newest suppression audit rows first.
func (d *DB) ListInhibitionAudit(ctx context.Context, limit int) ([]InhibitionAudit, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT id, rule_id, rule_name, source, trigger_dedup_key, suppressed_event_id, suppressed_dedup_key, reason, created_at FROM inhibition_audit ORDER BY id DESC LIMIT ?`), limit)
	if err != nil {
		return nil, fmt.Errorf("list inhibition audit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []InhibitionAudit
	for rows.Next() {
		var a InhibitionAudit
		if err := rows.Scan(&a.ID, &a.RuleID, &a.RuleName, &a.Source, &a.TriggerDedupKey, &a.SuppressedEventID, &a.SuppressedDedupKey, &a.Reason, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan inhibition audit: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ── mute intervals ─────────────────────────────────────────────────────

// ListMuteIntervals returns all named mute time intervals.
func (d *DB) ListMuteIntervals(ctx context.Context) ([]MuteInterval, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, name, cron_expr, timezone, exceptions_json, created_at, updated_at FROM mute_intervals ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list mute intervals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MuteInterval
	for rows.Next() {
		var m MuteInterval
		var exc string
		var created, updated int64
		if err := rows.Scan(&m.ID, &m.Name, &m.CronExpr, &m.Timezone, &exc, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan mute interval: %w", err)
		}
		_ = json.Unmarshal([]byte(exc), &m.Exceptions)
		if m.Exceptions == nil {
			m.Exceptions = []string{}
		}
		m.CreatedAt, m.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMuteInterval fetches one named time window by id.
func (d *DB) GetMuteInterval(ctx context.Context, id int64) (*MuteInterval, error) {
	all, err := d.ListMuteIntervals(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

// InsertMuteInterval persists a named mute time interval.
func (d *DB) InsertMuteInterval(ctx context.Context, m *MuteInterval) error {
	if m.Exceptions == nil {
		m.Exceptions = []string{}
	}
	exc, _ := json.Marshal(m.Exceptions)
	now := nowMS()
	err := d.QueryRowContext(ctx, d.Rebind(`INSERT INTO mute_intervals (name, cron_expr, timezone, exceptions_json, created_at, updated_at) VALUES (?,?,?,?,?,?) RETURNING id`),
		m.Name, m.CronExpr, m.Timezone, string(exc), now, now).Scan(&m.ID)
	if err != nil {
		return fmt.Errorf("insert mute interval: %w", err)
	}
	m.CreatedAt, m.UpdatedAt = time.UnixMilli(now), time.UnixMilli(now)
	return nil
}

// UpdateMuteInterval updates a named mute time interval.
func (d *DB) UpdateMuteInterval(ctx context.Context, m *MuteInterval) error {
	if m.Exceptions == nil {
		m.Exceptions = []string{}
	}
	exc, _ := json.Marshal(m.Exceptions)
	res, err := d.ExecContext(ctx, d.Rebind(`UPDATE mute_intervals SET name = ?, cron_expr = ?, timezone = ?, exceptions_json = ?, updated_at = ? WHERE id = ?`),
		m.Name, m.CronExpr, m.Timezone, string(exc), nowMS(), m.ID)
	if err != nil {
		return fmt.Errorf("update mute interval: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteMuteInterval deletes a named mute time interval.
func (d *DB) DeleteMuteInterval(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, d.Rebind(`DELETE FROM mute_intervals WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete mute interval: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// FindMuteIntervalByName resolves `@name` references from silences and
// subscription quiet hours. Nil when absent.
func (d *DB) FindMuteIntervalByName(ctx context.Context, name string) (*MuteInterval, error) {
	all, err := d.ListMuteIntervals(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, nil
}
