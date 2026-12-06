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
