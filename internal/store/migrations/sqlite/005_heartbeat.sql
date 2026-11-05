-- Heartbeat watch (dead man's switch): monitored ingest tokens must POST
-- /api/ingest/heartbeat/{token} within their configured timeout, or the
-- watchdog raises a heartbeat.timeout event through the normal pipeline
-- (rules/silences/channels apply as usual). heartbeat_timeout_s = 0 means
-- the token is not monitored.
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_timeout_s INTEGER NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS heartbeat_state (
    token_id      INTEGER PRIMARY KEY,
    last_beat_ms  INTEGER NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'ok',
    alerted_at_ms INTEGER NOT NULL DEFAULT 0
);
