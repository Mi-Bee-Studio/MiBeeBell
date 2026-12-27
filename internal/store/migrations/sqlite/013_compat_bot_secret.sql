-- 013: compat robot ingest entries (#86). ingest_tokens gains an optional
-- per-entry secret used to verify platform signatures on the compat routes:
--   feishu-bot  X-Lark-Signature  (HMAC-SHA256 over ts\nnonce\nbody)
--   dingtalk-bot timestamp+sign   (HMAC-SHA256 over ts\nsecret)
-- wecom-bot has no signature mechanism (the route ignores this column).
-- Same trust level as the token column itself (plaintext in the DB);
-- the entry-management API never returns the value, only has_bot_secret.
ALTER TABLE ingest_tokens ADD COLUMN bot_secret TEXT NOT NULL DEFAULT '';
