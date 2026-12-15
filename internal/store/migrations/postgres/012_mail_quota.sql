-- Mail quota state (#72): calendar-bucketed per-mailbox send counters and
-- per-key stamps (min-interval gates). Store-backed on purpose — the
-- provider side counts real sends, so quota accounting must survive
-- restarts to stay meaningful.
CREATE TABLE IF NOT EXISTS mail_quota (
    k      TEXT NOT NULL,   -- limiter key ("acct:0", "rcpt:ops@example.com")
    bucket TEXT NOT NULL,   -- "hour" | "day" | "month"
    period TEXT NOT NULL,   -- calendar period: 2026-12-15T14 / 2026-12-15 / 2026-12
    cnt    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (k, bucket, period)
);
CREATE TABLE IF NOT EXISTS mail_stamp (
    k  TEXT PRIMARY KEY,    -- stamp key ("acct-last:0")
    ts INTEGER NOT NULL     -- unix seconds of the last recorded send
);
