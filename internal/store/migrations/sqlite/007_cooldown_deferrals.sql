-- Cooldown deferrals: a firing that re-opens an alert the user last saw
-- RESOLVED is a state change, so the cooldown may delay it but never eat
-- it. One row per dedup key holds the event to deliver once the window
-- ends; a resolve of the same key deletes the row. Persisted so a restart
-- keeps the promise (same rationale as escalations, ADR-019).
CREATE TABLE IF NOT EXISTS cooldown_deferrals (
    dedup_key  TEXT PRIMARY KEY,
    event_id   TEXT NOT NULL,
    rule_id    INTEGER NOT NULL,
    due_at     INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cooldown_deferrals_due ON cooldown_deferrals(due_at);

-- "what did the user last see for this dedup key" joins notifications by
-- event id (the cooldown gate asks it before deferring)
CREATE INDEX IF NOT EXISTS idx_notifications_event ON notifications(event_id);
