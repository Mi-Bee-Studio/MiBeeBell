-- Recovery notifications carry an explicit flag: channels render them as
-- "✅ resolved" instead of with the fault's severity icon, incident-style
-- channels resolve/close rather than re-trigger, and the UI / daily digest
-- stop counting recoveries as alerts. Backfilled from the paired event so
-- history is labelled too.
ALTER TABLE notifications ADD COLUMN resolved INTEGER NOT NULL DEFAULT 0;
UPDATE notifications SET resolved = 1
 WHERE event_id IN (SELECT id FROM events WHERE resolved_at IS NOT NULL);
