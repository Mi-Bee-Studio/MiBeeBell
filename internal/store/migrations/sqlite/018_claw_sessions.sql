-- Experimental clawbot session state (research 2026-12, the ClawBot/iLink
-- reply-context model): one live reply context per (bot app_id, user
-- openid). Rows are written by the core poller (internal/clawpoll) when an
-- inbound user message refreshes the 24h reply window; the channel adapter
-- consumes one unit of quota per outbound send (each inbound grants ~10
-- replies). Keyed by the bot's app_id -- not the Bell channel row name --
-- so rows shared by several channel rows of the same bot stay consistent
-- with the platform's per-bot quota.
CREATE TABLE IF NOT EXISTS claw_sessions (
    app_id          TEXT NOT NULL,
    openid          TEXT NOT NULL,
    context_token   TEXT NOT NULL,
    quota_remaining INTEGER NOT NULL DEFAULT 10,
    last_inbound_at INTEGER NOT NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (app_id, openid)
);