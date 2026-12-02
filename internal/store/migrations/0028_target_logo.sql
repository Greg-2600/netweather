-- A target's favicon, fetched once from its own origin and served from this
-- instance so a visitor's browser never contacts the target. The row is a
-- cache with a negative result as well as a positive one: a failure records
-- the kind and a short retry interval rather than deleting the row, so a site
-- that blocks the monitor is asked once a week at most.
CREATE TABLE IF NOT EXISTS target_logo (
    target_id     TEXT PRIMARY KEY REFERENCES target(id) ON DELETE CASCADE,
    status        TEXT NOT NULL,
    content_type  TEXT,
    bytes         BLOB,
    fetched_at    INTEGER NOT NULL,
    next_fetch_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS target_logo_next_fetch ON target_logo(next_fetch_at);
