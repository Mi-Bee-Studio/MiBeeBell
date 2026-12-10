-- Instance metadata key-value store. Holds machine-generated state that must
-- survive restarts but is not operator config (and so does not belong in the
-- yaml): today the stable device identity (meta key "device_id") that LAN
-- discovery exposes as the client-side binding anchor (scout app discovery
-- contract §8 — same semantics as the NVR's first-boot device_id).
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT NOT NULL PRIMARY KEY,
    value TEXT NOT NULL
);
