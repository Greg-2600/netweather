-- Opt-in webhook subscriptions for incident open/close events. A row is one
-- operator-created subscriber; the token is the unsubscribe capability and is
-- never reused. last_event suppresses a repeated delivery of the same event to
-- the same subscriber without keeping an unbounded delivery log.
CREATE TABLE IF NOT EXISTS incident_subscription (
    id          INTEGER PRIMARY KEY,
    token       TEXT NOT NULL UNIQUE,
    url         TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    disabled_at INTEGER,
    last_event  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS incident_subscription_active
    ON incident_subscription(disabled_at, created_at DESC);
