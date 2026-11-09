-- Per-person subscriptions (P2 subscription layer, M0): who receives which
-- notifications, where, and when. A subscription is an admin-maintained
-- record (name + selector + destination + preferences), not an account
-- (ADR-010). It expands AFTER the gates: a notification that passed every
-- gate fans out to each matching subscription — rules decide whether an
-- event alerts at all, subscriptions decide who hears it.
--
-- The destination is an existing channel (its type and credentials) plus
-- optional recipient overrides (ntfy topic, e-mail address, chat id, ...),
-- stored encrypted like channel config.
CREATE TABLE IF NOT EXISTS subscriptions (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    match_json      TEXT NOT NULL,
    channel         TEXT NOT NULL,
    overrides_json  TEXT NOT NULL DEFAULT '{}',
    quiet_hours     TEXT NOT NULL DEFAULT '',
    critical_bypass INTEGER NOT NULL DEFAULT 1,
    quiet_digest    INTEGER NOT NULL DEFAULT 1,
    notify_resolved INTEGER NOT NULL DEFAULT 1,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);

-- Delivery attempts made on a subscriber's behalf carry the subscription
-- (0 = a rule's own channel delivery).
ALTER TABLE deliveries ADD COLUMN subscription_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_deliveries_subscription ON deliveries(subscription_id, created_at);

-- The fan-out ledger: one row per (notification, subscription) decision —
-- delivered now, held for the quiet-hours summary, or dropped during quiet
-- hours. Held rows stay unflushed until the subscriber's window ends and
-- the summary went out. No foreign key: the ledger is pruned with the
-- notifications it describes (retention job), never blocks them.
CREATE TABLE IF NOT EXISTS notification_recipients (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id TEXT NOT NULL,
    subscription_id BIGINT NOT NULL,
    dedup_key       TEXT NOT NULL DEFAULT '',
    outcome         TEXT NOT NULL,
    flushed_at      BIGINT,
    created_at      BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_recipients_subscription ON notification_recipients(subscription_id, created_at);
CREATE INDEX IF NOT EXISTS idx_recipients_notification ON notification_recipients(notification_id);
CREATE INDEX IF NOT EXISTS idx_recipients_held ON notification_recipients(outcome, flushed_at);
