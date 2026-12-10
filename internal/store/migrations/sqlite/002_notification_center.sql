-- M8 Scout notification center (api.md §4): read state + the fields Bell
-- promises to keep stable for clients (snapshot_url, source reference).
ALTER TABLE notifications ADD COLUMN snapshot_url TEXT NOT NULL DEFAULT '';
ALTER TABLE notifications ADD COLUMN source TEXT NOT NULL DEFAULT '';
ALTER TABLE notifications ADD COLUMN source_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE notifications ADD COLUMN read_at INTEGER;
CREATE INDEX IF NOT EXISTS idx_notifications_read ON notifications(read_at, created_at DESC);
