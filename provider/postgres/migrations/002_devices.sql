-- devices maps users to FCM registration tokens.
-- Keyed by token (globally unique, issued by Google) so that repeated
-- registrations from the same browser collapse into one row, and so that a
-- token re-registered by a different user changes owner instead of leaving a
-- stale row that would leak notifications.
CREATE TABLE IF NOT EXISTS devices (
    token        TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    platform     TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_devices_user_id ON devices (user_id);
CREATE INDEX IF NOT EXISTS idx_devices_last_seen_at ON devices (last_seen_at);
