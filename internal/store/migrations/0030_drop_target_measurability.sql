-- Drop the transitional target-level measurability alias. Migration 0029 moved
-- the flag onto target_state, and every reader now uses that per-vantage row,
-- so the derived copy on target can no longer disagree with the source. The
-- pre-migration backup is the rollback point; the old value was already copied
-- onto the local target_state rows by 0029.
ALTER TABLE target DROP COLUMN measurability;
