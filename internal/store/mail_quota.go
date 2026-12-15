package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Compile-time: *DB satisfies the mail quota contract. bellapi can't import
// store (cycle), and the DB's Mail-prefixed methods keep the big surface
// collision-free — these four thin adapters bridge the naming.
var _ bellapi.QuotaLimiter = (*DB)(nil)

// Allow reserves one send (see MailAllow).
func (d *DB) Allow(key, bucket string, limit int, now time.Time) (bool, error) {
	return d.MailAllow(key, bucket, limit, now)
}

// Refund returns one reserved send (see MailRefund).
func (d *DB) Refund(key, bucket string, now time.Time) error {
	return d.MailRefund(key, bucket, now)
}

// LastStamp reads the last send instant (see MailLastStamp).
func (d *DB) LastStamp(key string) (time.Time, error) {
	return d.MailLastStamp(key)
}

// Stamp records a send instant (see MailStamp).
func (d *DB) Stamp(key string, now time.Time) error {
	return d.MailStamp(key, now)
}

// Mail quota state (#72): the store side of bellapi.QuotaLimiter. Calendar
// buckets in server-local time; all counters are atomic single-writer
// SQLite / row-locked Postgres transactions.

// quotaPeriod maps a bucket name to its calendar period key.
func quotaPeriod(bucket string, now time.Time) string {
	switch bucket {
	case "hour":
		return now.Format("2006-01-02T15")
	case "month":
		return now.Format("2006-01")
	default: // "day" and any future bucket uses the calendar day
		return now.Format("2006-01-02")
	}
}

// MailAllow atomically reserves one send for key in bucket's current
// calendar period. limit <= 0 is unlimited (always true, nothing stored).
func (d *DB) MailAllow(key, bucket string, limit int, now time.Time) (bool, error) {
	if limit <= 0 {
		return true, nil
	}
	period := quotaPeriod(bucket, now)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var cnt int
	err = tx.QueryRowContext(ctx,
		d.Rebind(`SELECT cnt FROM mail_quota WHERE k = ? AND bucket = ? AND period = ?`),
		key, bucket, period).Scan(&cnt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx,
			d.Rebind(`INSERT INTO mail_quota (k, bucket, period, cnt) VALUES (?, ?, ?, 1)`),
			key, bucket, period); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case cnt >= limit:
		return false, nil
	default:
		if _, err = tx.ExecContext(ctx,
			d.Rebind(`UPDATE mail_quota SET cnt = cnt + 1 WHERE k = ? AND bucket = ? AND period = ?`),
			key, bucket, period); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MailRefund returns one reserved send (send-failure path): the counter in
// bucket's current period goes down by one, never below zero. Refunds after
// the period rolled over are no-ops (the burned slot is gone anyway).
func (d *DB) MailRefund(key, bucket string, now time.Time) error {
	period := quotaPeriod(bucket, now)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.ExecContext(ctx,
		d.Rebind(`UPDATE mail_quota SET cnt = CASE WHEN cnt > 0 THEN cnt - 1 ELSE 0 END
			WHERE k = ? AND bucket = ? AND period = ?`),
		key, bucket, period)
	return err
}

// MailLastStamp reads the last recorded send instant for key (zero time
// when unset) — the read side of the min-interval gate.
func (d *DB) MailLastStamp(key string) (time.Time, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var prev int64
	err := d.QueryRowContext(ctx,
		d.Rebind(`SELECT ts FROM mail_stamp WHERE k = ?`), key).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(prev, 0), nil
}

// MailStamp records a send instant for key (call only after a successful
// send).
func (d *DB) MailStamp(key string, now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.ExecContext(ctx,
		d.Rebind(`INSERT INTO mail_stamp (k, ts) VALUES (?, ?)
			ON CONFLICT(k) DO UPDATE SET ts = excluded.ts`),
		key, now.Unix())
	return err
}
