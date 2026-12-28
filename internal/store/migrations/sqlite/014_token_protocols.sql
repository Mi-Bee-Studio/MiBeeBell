-- 014: per-token protocol set for the universal /hook/{token} ingest entry.
-- protocols is a JSON array of enabled protocol keys (webhook, alertmanager,
-- grafana, pagerduty, simple, bark, feishu, wecom, dingtalk); an empty array
-- is read back as "legacy = every protocol" so rows can never be locked out
-- by accident. Pre-existing rows backfill to ALL protocols: before this
-- migration each token-authed route accepted its own fixed protocol and the
-- global endpoints accepted any sender, so restricting upgraded tokens would
-- silently drop their traffic. New rows always store an explicit list.
ALTER TABLE ingest_tokens ADD COLUMN protocols TEXT NOT NULL DEFAULT '[]';
UPDATE ingest_tokens SET protocols = '["webhook","alertmanager","grafana","pagerduty","simple","bark","feishu","wecom","dingtalk"]';
