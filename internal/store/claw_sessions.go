package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// clawQuotaHint is the reply budget one inbound message grants when no
// fresher hint rode the event (platform rule of thumb; mirrors
// channel.ClawDefaultQuota on the channel side).
const clawQuotaHint = 10

// ClawSession is one live clawbot reply context (experimental channel): the
// context token an inbound user message granted, plus the reply quota it
// opened. Written by the core poller (internal/clawpoll), read by the
// channel adapter through the injected session store -- adapters
// themselves stay stateless (docs/channels.md, adapter contract).
type ClawSession struct {
	AppID          string
	OpenID         string
	ContextToken   string
	QuotaRemaining int
	LastInboundAt  time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UpsertClawSession refreshes the reply context a new inbound opened: the
// token replaces the old one and the quota resets (each inbound grants a
// fresh reply budget). ON CONFLICT upsert is portable across the two
// supported dialects (ADR-026).
func (d *DB) UpsertClawSession(ctx context.Context, s *ClawSession) error {
	now := time.Now()
	if s.LastInboundAt.IsZero() {
		s.LastInboundAt = now
	}
	s.CreatedAt, s.UpdatedAt = now, now
	_, err := d.ExecContext(ctx, d.Rebind(`
		INSERT INTO claw_sessions
			(app_id, openid, context_token, quota_remaining, last_inbound_at, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT (app_id, openid) DO UPDATE SET
			context_token = excluded.context_token,
			quota_remaining = excluded.quota_remaining,
			last_inbound_at = excluded.last_inbound_at,
			updated_at = excluded.updated_at`),
		s.AppID, s.OpenID, s.ContextToken, s.QuotaRemaining,
		s.LastInboundAt.UnixMilli(), s.CreatedAt.UnixMilli(), s.UpdatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("upsert claw session: %w", err)
	}
	return nil
}

// ConsumeClawSession atomically reserves one outbound reply slot: the
// session must be inside its TTL (the reply window anchored at the last
// inbound) and still have quota. The single conditional UPDATE is the whole
// gate (atomic under concurrency); when it matches no row the reason is
// diagnosed so the adapter surfaces an actionable, non-retryable error.
func (d *DB) ConsumeClawSession(ctx context.Context, appID, openid string, ttl time.Duration) (string, error) {
	cutoff := time.Now().Add(-ttl)
	res, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE claw_sessions SET quota_remaining = quota_remaining - 1, updated_at = ?
		 WHERE app_id = ? AND openid = ? AND quota_remaining > 0 AND last_inbound_at >= ?`),
		nowMS(), appID, openid, cutoff.UnixMilli())
	if err != nil {
		return "", fmt.Errorf("consume claw session: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", d.clawSessionWhy(ctx, appID, openid, cutoff)
	}
	var token string
	if err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT context_token FROM claw_sessions WHERE app_id = ? AND openid = ?`),
		appID, openid).Scan(&token); err != nil {
		return "", fmt.Errorf("read claw session token: %w", err)
	}
	return token, nil
}

// clawSessionWhy explains why the consume UPDATE matched no row.
func (d *DB) clawSessionWhy(ctx context.Context, appID, openid string, cutoff time.Time) error {
	var quota int
	var lastInbound int64
	err := d.QueryRowContext(ctx, d.Rebind(
		`SELECT quota_remaining, last_inbound_at FROM claw_sessions WHERE app_id = ? AND openid = ?`),
		appID, openid).Scan(&quota, &lastInbound)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no reply session for this openid -- the user must message the bot first (24h window)")
	}
	if err != nil {
		return fmt.Errorf("read claw session: %w", err)
	}
	if lastInbound < cutoff.UnixMilli() {
		return fmt.Errorf("reply window expired at %s -- the user must message the bot again",
			time.UnixMilli(lastInbound).Format(time.RFC3339))
	}
	return fmt.Errorf("reply quota exhausted -- each inbound message grants about %d replies", clawQuotaHint)
}

// RefundClawSession returns one reply slot after a failed send (quota must
// not burn on errors -- the mail quota Refund rule). Best-effort; a refund
// racing a fresh upsert may lose itself against the new quota, which is
// harmless (the next inbound resets the budget anyway).
func (d *DB) RefundClawSession(ctx context.Context, appID, openid string) error {
	_, err := d.ExecContext(ctx, d.Rebind(
		`UPDATE claw_sessions SET quota_remaining = quota_remaining + 1, updated_at = ?
		 WHERE app_id = ? AND openid = ?`), nowMS(), appID, openid)
	if err != nil {
		return fmt.Errorf("refund claw session: %w", err)
	}
	return nil
}

// DeleteStaleClawSessions prunes sessions idle beyond the window (hygiene:
// expired sessions already fail the TTL check; this keeps the table small).
func (d *DB) DeleteStaleClawSessions(ctx context.Context, olderThan time.Duration) (int64, error) {
	res, err := d.ExecContext(ctx, d.Rebind(
		`DELETE FROM claw_sessions WHERE last_inbound_at < ?`),
		time.Now().Add(-olderThan).UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("delete stale claw sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
