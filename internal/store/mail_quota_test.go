package store

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailAllowCalendarBuckets(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 15, 14, 30, 0, 0, time.Local)

	// hour bucket: limit 2 — third send inside the same calendar hour is denied
	for i := 0; i < 2; i++ {
		ok, err := db.MailAllow("acct:0", "hour", 2, now)
		require.NoError(t, err)
		assert.True(t, ok, "send %d inside cap", i+1)
	}
	ok, err := db.MailAllow("acct:0", "hour", 2, now)
	require.NoError(t, err)
	assert.False(t, ok, "over the hourly cap")

	// same instant, other key is independent
	ok, err = db.MailAllow("acct:1", "hour", 2, now)
	require.NoError(t, err)
	assert.True(t, ok)

	// next calendar hour resets the bucket
	later := now.Add(time.Hour)
	ok, err = db.MailAllow("acct:0", "hour", 2, later)
	require.NoError(t, err)
	assert.True(t, ok, "new calendar hour = fresh bucket")

	// day bucket counts across hours of the same day
	ok, err = db.MailAllow("acct:0", "day", 100, now)
	require.NoError(t, err)
	assert.True(t, ok)
	// the hour-limited sends above did not touch the day counter: count 1 → cap 1 denies
	ok, err = db.MailAllow("acct:daycap", "day", 1, now)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = db.MailAllow("acct:daycap", "day", 1, later)
	require.NoError(t, err)
	assert.False(t, ok, "second send same calendar day hits the day cap")

	// unlimited (limit <= 0) never stores and always allows
	ok, err = db.MailAllow("acct:free", "month", 0, now)
	require.NoError(t, err)
	assert.True(t, ok)
	var cnt int
	err = db.QueryRow(`SELECT cnt FROM mail_quota WHERE k = 'acct:free'`).Scan(&cnt)
	assert.ErrorIs(t, err, sql.ErrNoRows, "unlimited sends store no counter row")
}

func TestMailRefund(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)

	ok, err := db.MailAllow("acct:0", "hour", 1, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = db.MailAllow("acct:0", "hour", 1, now)
	require.NoError(t, err)
	require.False(t, ok, "cap reached")

	// refund reopens the slot (send failed → quota must not burn)
	require.NoError(t, db.MailRefund("acct:0", "hour", now))
	ok, err = db.MailAllow("acct:0", "hour", 1, now)
	require.NoError(t, err)
	assert.True(t, ok)

	// refund never goes negative (double refund then allow still works)
	require.NoError(t, db.MailRefund("acct:0", "hour", now))
	require.NoError(t, db.MailRefund("acct:0", "hour", now))
	ok, err = db.MailAllow("acct:0", "hour", 1, now)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestMailStamps(t *testing.T) {
	db := openTestDB(t)
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)

	prev, err := db.MailLastStamp("acct-last:0")
	require.NoError(t, err)
	assert.True(t, prev.IsZero(), "unset stamp reads as zero time")

	require.NoError(t, db.MailStamp("acct-last:0", t0))
	prev, err = db.MailLastStamp("acct-last:0")
	require.NoError(t, err)
	assert.Equal(t, t0.Unix(), prev.Unix())

	t1 := t0.Add(time.Minute)
	require.NoError(t, db.MailStamp("acct-last:0", t1))
	prev, err = db.MailLastStamp("acct-last:0")
	require.NoError(t, err)
	assert.Equal(t, t1.Unix(), prev.Unix(), "stamp overwrites")
}
