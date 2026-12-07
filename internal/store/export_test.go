package store

import (
	"context"
	"time"
)

// InsertScopeSampleForTest writes one scope_sample row directly. Tests use it
// when they need an exact baseline value without driving the confirmation rules
// that a real probe would go through.
func InsertScopeSampleForTest(ctx context.Context, s *Store, scope, value string, at time.Time, health, coverage float64) error {
	bucket := at.UTC().Truncate(time.Hour).UnixMilli() / 3600000
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO scope_sample (scope, scope_value, bucket, health, coverage, measurable, judgeable)
		VALUES (?, ?, ?, ?, ?, 1, 1)
		ON CONFLICT (scope, scope_value, bucket) DO UPDATE SET
			health = excluded.health, coverage = excluded.coverage,
			measurable = excluded.measurable, judgeable = excluded.judgeable`,
		scope, value, bucket, health, coverage)
	return err
}

// UpsertRollup5mForTest writes one 5-minute rollup row directly. Fold tests and
// the fold benchmark use it to simulate a late observation without replaying a
// whole probe batch through the confirmation rules.
func UpsertRollup5mForTest(ctx context.Context, s *Store, targetID, vantageID string, at time.Time, n int) error {
	bucket := at.UTC().UnixMilli() / 300000
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO rollup_5m (
			target_id, vantage_id, bucket, n, up, degraded, down, blocked, unknown
		) VALUES (?, ?, ?, ?, ?, 0, 0, 0, 0)
		ON CONFLICT (target_id, vantage_id, bucket) DO UPDATE SET
			n = excluded.n, up = excluded.up`,
		targetID, vantageID, bucket, n, n)
	return err
}
