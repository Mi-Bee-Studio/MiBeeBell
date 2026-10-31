-- ADR-034: ingest webhook tokens become DB-backed (web-managed, hot-reload).
-- config.yaml ingest.webhook_tokens seeds this table on first boot only.
CREATE TABLE ingest_tokens (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT NOT NULL DEFAULT '',
    token          TEXT NOT NULL UNIQUE,
    default_source TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);
