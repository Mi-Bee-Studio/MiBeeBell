-- MiBeeBell schema 001 (PostgreSQL dialect) — kept in lockstep with
-- migrations/sqlite/001_init.sql per ADR-026 §1a (same PR, same version).
-- Driver itself arrives in a later release; schema parity starts now.

CREATE TABLE IF NOT EXISTS events (
    id           TEXT PRIMARY KEY,
    source       TEXT NOT NULL,
    source_ref   TEXT NOT NULL DEFAULT '',
    type         TEXT NOT NULL,
    severity     TEXT NOT NULL,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    tags_json    TEXT NOT NULL DEFAULT '{}',
    dedup_key    TEXT NOT NULL,
    dedup_count  BIGINT NOT NULL DEFAULT 1,
    snapshot_url TEXT NOT NULL DEFAULT '',
    node         TEXT NOT NULL DEFAULT '',
    fired_at     BIGINT NOT NULL,
    resolved_at  BIGINT,
    raw_json     TEXT NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_dedup  ON events(dedup_key, created_at);
CREATE INDEX IF NOT EXISTS idx_events_query  ON events(created_at DESC, severity);
CREATE INDEX IF NOT EXISTS idx_events_source ON events(source, type);

CREATE TABLE IF NOT EXISTS rules (
    id                      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name                    TEXT NOT NULL UNIQUE,
    match_json              TEXT NOT NULL,
    channels                TEXT NOT NULL,
    cooldown_seconds        INTEGER NOT NULL DEFAULT 300,
    dedup_seconds           INTEGER NOT NULL DEFAULT 60,
    escalate_after_seconds  INTEGER,
    escalate_to             TEXT,
    persist_filter          INTEGER NOT NULL DEFAULT 3,
    notify_resolved         INTEGER NOT NULL DEFAULT 1,
    enabled                 INTEGER NOT NULL DEFAULT 1,
    priority                INTEGER NOT NULL DEFAULT 100,
    last_triggered_at       BIGINT,
    created_at              BIGINT NOT NULL,
    updated_at              BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS channels (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    type          TEXT NOT NULL,
    config_json   TEXT NOT NULL,
    proxy         TEXT NOT NULL DEFAULT '',
    enabled       INTEGER NOT NULL DEFAULT 1,
    health_status TEXT NOT NULL DEFAULT 'ok',
    last_probe_at BIGINT,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS silences (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    match_json TEXT NOT NULL,
    starts_at  BIGINT NOT NULL,
    ends_at    BIGINT NOT NULL,
    cron_expr  TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT 'admin',
    comment    TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS notifications (
    id         TEXT PRIMARY KEY,
    event_id   TEXT NOT NULL REFERENCES events(id),
    rule_id    BIGINT,
    severity   TEXT NOT NULL,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    lang       TEXT NOT NULL DEFAULT 'zh-CN',
    escalated  INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notifications_time ON notifications(created_at DESC);

CREATE TABLE IF NOT EXISTS deliveries (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    channel_name    TEXT NOT NULL,
    status          TEXT NOT NULL,
    attempt         INTEGER NOT NULL DEFAULT 0,
    next_retry_at   BIGINT,
    response_code   INTEGER,
    error           TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deliveries_notif  ON deliveries(notification_id);
CREATE INDEX IF NOT EXISTS idx_deliveries_status ON deliveries(status, updated_at);

CREATE TABLE IF NOT EXISTS escalations (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    dedup_key       TEXT NOT NULL,
    due_at          BIGINT NOT NULL,
    fired           INTEGER NOT NULL DEFAULT 0,
    cancelled       INTEGER NOT NULL DEFAULT 0,
    created_at      BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_escalations_due ON escalations(fired, cancelled, due_at);

CREATE TABLE IF NOT EXISTS feedback (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    action          TEXT NOT NULL,
    actor           TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL
);
