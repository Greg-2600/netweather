-- Per vantage measurability. The flag was a single column on target, so one
-- vantage's bot wall could speak for every vantage. It belongs on target_state,
-- which is already keyed by (target_id, vantage_id).
--
-- During the alias period target.measurability stays a derived copy of the
-- primary ('local') vantage. The backfill copies the existing target value onto
-- the local rows only; other vantages start at 'ok' and learn their own value
-- on the next refresh. It is one bounded UPDATE inside the migration
-- transaction, and the migrator takes a pre-migration backup first.
ALTER TABLE target_state ADD COLUMN measurability TEXT NOT NULL DEFAULT 'ok'
    CHECK (measurability IN ('ok', 'mostly_blocked', 'unmeasurable'));
ALTER TABLE target_state ADD COLUMN measurability_reason TEXT;
ALTER TABLE target_state ADD COLUMN measurability_at INTEGER;

UPDATE target_state SET measurability = (
    SELECT t.measurability FROM target t
    WHERE t.id = target_state.target_id
)
WHERE vantage_id = 'local';
