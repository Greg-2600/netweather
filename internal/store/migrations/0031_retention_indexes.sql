-- Retention predicates (SCHEMA.md §11). The rollup tables, scope_sample, and
-- probe_archive are ordered by target and bucket, so deleting the oldest rows
-- by bucket alone could not use their primary key: every ten-minute prune
-- scanned the whole retained window to find the handful of rows that had just
-- aged out. external_event is pruned on observed_at, self_check on ts, and
-- dns_observation on last_seen; their existing indexes lead with another
-- column and cannot serve the range. These indexes keep the retention pass
-- proportional to the rows it deletes rather than the rows it keeps.
CREATE INDEX IF NOT EXISTS probe_archive_ts ON probe_archive(ts);
CREATE INDEX IF NOT EXISTS rollup_5m_bucket ON rollup_5m(bucket);
CREATE INDEX IF NOT EXISTS rollup_1h_bucket ON rollup_1h(bucket);
CREATE INDEX IF NOT EXISTS rollup_1d_bucket ON rollup_1d(bucket);
CREATE INDEX IF NOT EXISTS external_event_observed ON external_event(observed_at);
CREATE INDEX IF NOT EXISTS self_check_ts ON self_check(ts);
CREATE INDEX IF NOT EXISTS scope_sample_bucket ON scope_sample(bucket);
CREATE INDEX IF NOT EXISTS dns_observation_last_seen ON dns_observation(last_seen);
