-- Persistent iLink getUpdates cursor per ClawBot bot identity. The server
-- returns get_updates_buf on every poll; persisting the non-empty cursor
-- across restarts keeps the bot's inbound reply windows (context_token)
-- from being missed.
CREATE TABLE IF NOT EXISTS claw_cursors (
    bot_id          TEXT NOT NULL PRIMARY KEY,
    get_updates_buf TEXT NOT NULL,
    updated_at      INTEGER NOT NULL
);
