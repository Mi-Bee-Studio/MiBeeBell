-- Daily digest (P0-3): one row of delivery-once state. The runner records
-- the day it last sent (local date string) so restarts never double-send.
CREATE TABLE IF NOT EXISTS digest_state (
    name         TEXT PRIMARY KEY,
    last_day     TEXT NOT NULL DEFAULT '',
    last_sent_ms INTEGER NOT NULL DEFAULT 0
);
