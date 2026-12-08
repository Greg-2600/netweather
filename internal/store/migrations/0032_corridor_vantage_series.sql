-- Corridor vantages and like-with-like series (SCHEMA.md §10, DESIGN.md §9).
-- Existing samples keep vantage 'direct' and series '', so they never mix with
-- a new series or draw on the same baseline line as the RIPE Atlas anchors.
ALTER TABLE corridor_sample ADD COLUMN vantage TEXT NOT NULL DEFAULT 'direct';
ALTER TABLE corridor_sample ADD COLUMN series TEXT NOT NULL DEFAULT '';
ALTER TABLE corridor_sample ADD COLUMN near_ms REAL;
ALTER TABLE corridor_sample ADD COLUMN far_ms REAL;
