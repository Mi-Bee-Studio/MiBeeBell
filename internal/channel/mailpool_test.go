package channel

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeLimiter is an in-memory bellapi.QuotaLimiter (mirrors the store
// semantics: calendar-bucket counters + per-key stamps).
type fakeLimiter struct {
	counts map[string]int // key|bucket|period → count
	stamps map[string]time.Time
	failOn map[string]bool // key|bucket → simulate limiter errors (fail-open path)
}

func newFakeLimiter() *fakeLimiter {
	return &fakeLimiter{counts: map[string]int{}, stamps: map[string]time.Time{}, failOn: map[string]bool{}}
}

func flKey(key, bucket, period string) string { return key + "|" + bucket + "|" + period }

func (f *fakeLimiter) Allow(key, bucket string, limit int, now time.Time) (bool, error) {
	if f.failOn[key+"|"+bucket] {
		return false, errors.New("limiter down")
	}
	if limit <= 0 {
		return true, nil
	}
	period := quotaPeriodForTest(bucket, now)
	k := flKey(key, bucket, period)
	if f.counts[k] >= limit {
		return false, nil
	}
	f.counts[k]++
	return true, nil
}

func (f *fakeLimiter) Refund(key, bucket string, now time.Time) error {
	period := quotaPeriodForTest(bucket, now)
	k := flKey(key, bucket, period)
	if f.counts[k] > 0 {
		f.counts[k]--
	}
	return nil
}

func (f *fakeLimiter) LastStamp(key string) (time.Time, error) {
	return f.stamps[key], nil
}

func (f *fakeLimiter) Stamp(key string, now time.Time) error {
	f.stamps[key] = now
	return nil
}

func quotaPeriodForTest(bucket string, now time.Time) string {
	switch bucket {
	case "hour":
		return now.Format("2006-01-02T15")
	case "month":
		return now.Format("2006-01")
	default:
		return now.Format("2006-01-02")
	}
}

var mailNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.Local)

func poolFrom(t *testing.T, cfg map[string]string) *mailPool {
	t.Helper()
	p, err := parseMailPool(cfg)
	require.NoError(t, err)
	return p
}

func TestParseMailPoolAccountsJSON(t *testing.T) {
	p := poolFrom(t, map[string]string{
		"accounts_json": `[{"host":"smtp.a.com","from":"a@example.com","limits":{"hour":10}},
			{"host":"smtp.b.com","port":"465","from":"b@example.com","min_interval_seconds":60}]`,
		"per_recipient_per_hour": "3",
	})
	require.Len(t, p.accounts, 2)
	assert.Equal(t, "25", p.accounts[0].Port, "default port")
	assert.Equal(t, 10, p.accounts[0].Limits.Hour)
	assert.Equal(t, 60.0, p.accounts[1].MinIntervalSeconds)
	assert.Equal(t, 3, p.perRcptHour)
}

func TestParseMailPoolValidation(t *testing.T) {
	_, err := parseMailPool(map[string]string{"accounts_json": "not-json"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "accounts_json")

	_, err = parseMailPool(map[string]string{"accounts_json": "[]"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")

	_, err = parseMailPool(map[string]string{"accounts_json": `[{"host":"h"}]`})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "account 0")

	_, err = parseMailPool(map[string]string{"per_recipient_per_hour": "-3"})
	require.Error(t, err)
}

// quota-capped account is skipped; the round-robin cursor lands on the
// healthy account and mail still goes out.
func TestMailPoolSkipsCappedAccount(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	lim.failOn["acct:0|hour"] = true // limiter errors fail OPEN, so cap acct:0 by a real denial instead:
	lim.failOn = map[string]bool{}
	// pre-burn acct:0's hourly budget by denying through a limit — the fake
	// mirrors limits from the account config, so emulate via a maxed counter:
	lim.counts["acct:0|hour|2026-12-15T10"] = 5
	mailQuota = lim

	var calledHost string
	p := poolFrom(t, map[string]string{"accounts_json": `[
		{"host":"smtp.a.com","from":"a@example.com","limits":{"hour":1}},
		{"host":"smtp.b.com","from":"b@example.com"}]`})
	p.send = func(addr, _, _, _ string, _ []string, _ []byte) error {
		calledHost = addr
		return nil
	}
	require.NoError(t, p.deliver(mailNow, []string{"ops@example.com"}, "s", "b"))
	assert.Equal(t, "smtp.b.com:25", calledHost, "capped account skipped")
	// cursor moved past the delivered account; the capped one comes next round
	assert.Equal(t, 0, p.rr)
}

// a failed send refunds the reserve and the next account takes over.
func TestMailPoolRefundsOnSendFailure(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	mailQuota = lim

	p := poolFrom(t, map[string]string{"accounts_json": `[
		{"host":"smtp.a.com","from":"a@example.com","limits":{"hour":1}},
		{"host":"smtp.b.com","from":"b@example.com","limits":{"hour":10}}]`})
	p.send = func(addr, _, _, _ string, _ []string, _ []byte) error {
		if addr == "smtp.a.com:25" {
			return errors.New("smtp a down")
		}
		return nil
	}
	require.NoError(t, p.deliver(mailNow, []string{"ops@example.com"}, "s", "b"))
	// acct:0's hourly reserve must be refunded — the mailbox keeps its quota
	assert.Equal(t, 0, lim.counts["acct:0|hour|2026-12-15T10"])
	assert.Equal(t, 1, lim.counts["acct:1|hour|2026-12-15T10"])
}

// min_interval: a mailbox that just sent sits out its interval.
func TestMailPoolMinInterval(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	mailQuota = lim

	p := poolFrom(t, map[string]string{"accounts_json": `[
		{"host":"smtp.a.com","from":"a@example.com","min_interval_seconds":60},
		{"host":"smtp.b.com","from":"b@example.com"}]`})
	var hosts []string
	p.send = func(addr, _, _, _ string, _ []string, _ []byte) error {
		hosts = append(hosts, addr)
		return nil
	}
	require.NoError(t, p.deliver(mailNow, []string{"o@example.com"}, "s", "b"))
	require.NoError(t, p.deliver(mailNow.Add(5*time.Second), []string{"o@example.com"}, "s", "b"))
	assert.Equal(t, []string{"smtp.a.com:25", "smtp.b.com:25"}, hosts,
		"second send 5s later skips the mailbox inside its 60s min_interval")

	// after the interval passes, the mailbox is usable again
	require.NoError(t, p.deliver(mailNow.Add(90*time.Second), []string{"o@example.com"}, "s", "b"))
	assert.Equal(t, "smtp.a.com:25", hosts[len(hosts)-1])
}

// per-recipient cap drops only the capped recipient; everyone capped → error.
func TestMailPoolPerRecipientCap(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	mailQuota = lim

	p := poolFrom(t, map[string]string{
		"accounts_json":          `[{"host":"smtp.a.com","from":"a@example.com"}]`,
		"per_recipient_per_hour": "2",
	})
	var gotTo []string
	p.send = func(_ string, _, _, _ string, to []string, _ []byte) error {
		gotTo = to
		return nil
	}
	rcpt := []string{"hot@example.com", "cold@example.com"}
	for i := 0; i < 2; i++ {
		require.NoError(t, p.deliver(mailNow, rcpt, "s", "b"))
	}
	// hot@ and cold@ each used 2 of their 2/hour budget; a third send mixing
	// in a fresh recipient goes to the fresh one only
	third := []string{"hot@example.com", "fresh@example.com"}
	require.NoError(t, p.deliver(mailNow, third, "s", "b"))
	assert.Equal(t, []string{"fresh@example.com"}, gotTo)

	// everyone in the list capped → explicit error (audit-visible)
	err := p.deliver(mailNow, []string{"fresh@example.com"}, "s", "b")
	require.NoError(t, err) // fresh's 2nd send is within cap
	err = p.deliver(mailNow, []string{"fresh@example.com"}, "s", "b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "per-recipient cap")
}

// all accounts quota-capped → explicit error (audit-visible, not silent).
func TestMailPoolAllCapped(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	mailQuota = lim

	p := poolFrom(t, map[string]string{"accounts_json": `[
		{"host":"smtp.a.com","from":"a@example.com","limits":{"hour":1}},
		{"host":"smtp.b.com","from":"b@example.com","limits":{"hour":1}}]`})
	p.send = func(string, string, string, string, []string, []byte) error { return nil }
	require.NoError(t, p.deliver(mailNow, []string{"o@example.com"}, "s", "b"))
	require.NoError(t, p.deliver(mailNow, []string{"o@example.com"}, "s", "b"))
	err := p.deliver(mailNow, []string{"o@example.com"}, "s", "b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quota-capped")
}

// nil limiter = legacy unlimited behavior (existing configs keep working).
func TestMailPoolLegacyUnlimited(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	mailQuota = nil

	p := poolFrom(t, map[string]string{
		"host": "smtp.example.com", "port": "465", "username": "u", "password": "p",
		"from": "bell@example.com", "to": "a@x.com",
	})
	require.Len(t, p.accounts, 1)
	var gotFrom string
	p.send = func(_, _, _ string, from string, _ []string, _ []byte) error {
		gotFrom = from
		return nil
	}
	for i := 0; i < 5; i++ {
		require.NoError(t, p.deliver(mailNow, []string{"a@x.com"}, "s", "b"))
	}
	assert.Equal(t, "bell@example.com", gotFrom)
}
