-- When a target was last observed up. The confirmed state alone cannot answer
-- "how long has this been down", because a down target's probes are all
-- failures. The column is NULL when no up observation is on record, which the
-- UI states honestly ("no up observation on record") instead of guessing.
--
-- The backfill reads only rows that still exist (raw probes are kept for 72
-- hours), uses the probe_target_ts index, and is a single bounded UPDATE inside
-- the migration transaction. A pre-migration backup is taken by the migrator.
ALTER TABLE target_state ADD COLUMN last_up_at INTEGER;

UPDATE target_state SET last_up_at = (
    SELECT MAX(p.ts) FROM probe p
    WHERE p.target_id = target_state.target_id
      AND p.vantage_id = target_state.vantage_id
      AND p.state IN ('up', 'up_reachability')
);
