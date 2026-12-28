-- #130: explicit inhibition rules, suppression audit, and named mute
-- time intervals (shared by silences and invoice quiet hours).
CREATE TABLE IF NOT EXISTS inhibition_rules (
    id                 INTEGER PRIMARY KEY,
    name               TEXT NOT NULL UNIQUE,
    source_match_json  TEXT NOT NULL,
    triggers_on_json   TEXT NOT NULL,
    suppress_match_json TEXT NOT NULL,
    expires_after_s    INTEGER NOT NULL DEFAULT 3600,
    enabled            INTEGER NOT NULL DEFAULT 1,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS inhibition_state (
    rule_id           INTEGER NOT NULL,
    source            TEXT NOT NULL,
    trigger_dedup_key TEXT NOT NULL,
    activated_at      INTEGER NOT NULL,
    expires_at        INTEGER NOT NULL,
    PRIMARY KEY (rule_id, source)
);
CREATE INDEX IF NOT EXISTS idx_inhibition_state_expires ON inhibition_state(expires_at);
CREATE TABLE IF NOT EXISTS inhibition_audit (
    id                   INTEGER PRIMARY KEY,
    rule_id              INTEGER NOT NULL,
    rule_name            TEXT NOT NULL DEFAULT '',
    source               TEXT NOT NULL,
    trigger_dedup_key    TEXT NOT NULL,
    suppressed_event_id  TEXT NOT NULL,
    suppressed_dedup_key TEXT NOT NULL DEFAULT '',
    reason               TEXT NOT NULL DEFAULT '',
    created_at           INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inhibition_audit_time ON inhibition_audit(created_at DESC);
CREATE TABLE IF NOT EXISTS mute_intervals (
    id              INTEGER PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    cron_expr       TEXT NOT NULL,
    timezone        TEXT NOT NULL DEFAULT '',
    exceptions_json TEXT NOT NULL DEFAULT '[]',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
