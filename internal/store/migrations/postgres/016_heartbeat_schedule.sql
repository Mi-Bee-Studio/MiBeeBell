-- #128: richer heartbeat schedules (cron / systemd OnCalendar / interval),
-- timezone, grace period, expected source_ref and missed-N tolerance.
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_schedule TEXT NOT NULL DEFAULT '';
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_timezone TEXT NOT NULL DEFAULT '';
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_grace_s INTEGER NOT NULL DEFAULT 0;
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_source_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE ingest_tokens ADD COLUMN heartbeat_missed_n INTEGER NOT NULL DEFAULT 1;
