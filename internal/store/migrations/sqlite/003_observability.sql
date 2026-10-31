-- ADR-032/033 observability columns on notifications: the AI degradation
-- annotation (which analyzer degraded, why) and the pipeline trace id, so a
-- delivered notification is queryable both by "AI was degraded" and by
-- trace — the "可标注、可发现" contract.
ALTER TABLE notifications ADD COLUMN ai_status TEXT NOT NULL DEFAULT '';
ALTER TABLE notifications ADD COLUMN trace_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_notifications_trace ON notifications(trace_id);
