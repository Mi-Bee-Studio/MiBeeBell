package bellapi

import "time"

// QuotaLimiter is the outbound-send state contract for rate-bound channels
// (the SMTP account pool today, #72). Implementations back the counters
// with a durable store so quota accounting survives restarts — the provider
// side counts real sends regardless of process restarts.
//
// Periods are CALENDAR buckets in server-local time (hour = top of hour,
// day = local midnight, month = the 1st), matching how mailbox / SMS
// providers report their quota windows.
type QuotaLimiter interface {
	// Allow atomically reserves one send for key inside bucket's current
	// calendar period; returns false once the count would exceed limit.
	// limit <= 0 means unlimited (nothing is stored or counted).
	Allow(key, bucket string, limit int, now time.Time) (bool, error)

	// Refund returns one previously-reserved send (the send-failure path —
	// quota must not burn on errors).
	Refund(key, bucket string, now time.Time) error

	// LastStamp reads the last recorded send instant for key (zero time
	// when unset) — the read side of the min-interval gate.
	LastStamp(key string) (time.Time, error)

	// Stamp records a send instant for key (only called after a successful
	// send).
	Stamp(key string, now time.Time) error
}
