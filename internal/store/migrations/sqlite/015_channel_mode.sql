-- 015: explicit channel mode (#111, v0.3 breaking).
-- broadcast = first-layer rule channel (recipient fields required),
-- template  = per-person subscription destination template only.
-- Existing rows are classified in Go right after the migration runs
-- (config may be encrypted, so SQL cannot inspect recipient fields):
-- rows with a non-empty recipient field become broadcast, rows of
-- recipient-capable types without one become template.
ALTER TABLE channels ADD COLUMN mode TEXT NOT NULL DEFAULT '';
