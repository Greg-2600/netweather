package store //nolint:testpackage // seeds a transaction and inspects the migration's indexes directly

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// retentionIndexes are the indexes migration 0031 adds for the prune predicates.
// The benchmark drops them to measure the pre-migration scan, and the test below
// keeps the migration from silently losing one.
var retentionIndexes = []string{
	"probe_archive_ts",
	"rollup_5m_bucket",
	"rollup_1h_bucket",
	"rollup_1d_bucket",
	"external_event_observed",
	"self_check_ts",
	"scope_sample_bucket",
	"dns_observation_last_seen",
}

// seedPruneBench fills the retained window the ten-minute maintenance pass sees
// at the field-trial fleet: seven days of 5-minute rollups, thirty days of
// hourly rollups, a year of daily rollups, and the 28-week scope baseline. The
// rows stop at the retention boundary, so a steady-state prune deletes almost
// nothing and the measurement is the scan it performs to discover that.
func seedPruneBench(b *testing.B, s *Store, now time.Time, targets int) {
	b.Helper()
	ctx := context.Background()

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	rollups := []struct {
		table   string
		span    int64
		divisor int64
		vantage string
	}{
		{"rollup_5m", 7 * 24 * 12, 300000, "local"},
		{"rollup_1h", 30 * 24, 3600000, "local"},
		{"rollup_1d", 365, 86400000, "local"},
	}
	for _, r := range rollups {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO `+r.table+`
			(target_id, vantage_id, bucket, n, up, degraded, down, blocked, unknown)
			VALUES (?, ?, ?, 1, 1, 0, 0, 0, 0)`)
		if err != nil {
			b.Fatal(err)
		}
		bucketNow := now.UnixMilli() / r.divisor
		for target := 0; target < targets; target++ {
			id := "target-" + strconv.Itoa(target)
			for i := int64(0); i < r.span; i++ {
				if _, err := stmt.ExecContext(ctx, id, r.vantage, bucketNow-i); err != nil {
					_ = stmt.Close()
					b.Fatal(err)
				}
			}
		}
		if err := stmt.Close(); err != nil {
			b.Fatal(err)
		}
	}

	stmt, err := tx.PrepareContext(ctx, `INSERT INTO scope_sample
		(scope, scope_value, bucket, health, coverage, measurable, judgeable)
		VALUES ('asn', ?, ?, 1, 1, 1, 1)`)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = stmt.Close() }()
	bucketNow := now.UnixMilli() / 3600000
	for scope := 0; scope < targets; scope++ {
		value := "AS" + strconv.Itoa(scope)
		for i := int64(0); i < 28*7*24; i++ {
			if _, err := stmt.ExecContext(ctx, value, bucketNow-i); err != nil {
				b.Fatal(err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkPruneSteadyState measures one ten-minute retention pass on a
// 125,000-row database. The plain sub-benchmark drops the migration 0031
// indexes first so the scan cost they remove stays visible beside the indexed
// cost.
func BenchmarkPruneSteadyState(b *testing.B) {
	for _, indexed := range []bool{false, true} {
		name := "plain"
		if indexed {
			name = "indexed"
		}
		b.Run(name, func(b *testing.B) {
			ctx := context.Background()
			s, err := Open(ctx, filepath.Join(b.TempDir(), "prune-bench.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = s.Close() })

			if !indexed {
				for _, index := range retentionIndexes {
					if _, err := s.writer.ExecContext(ctx, `DROP INDEX `+index); err != nil {
						b.Fatal(err)
					}
				}
			}

			now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
			seedPruneBench(b, s, now, 16)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.Prune(ctx, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestRetentionIndexesExist guards the migration's indexes. Without them the
// prune still returns the same rows, so only an explicit check catches a
// regression back to full-table scans.
func TestRetentionIndexesExist(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "retention-indexes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	rows, err := s.reader.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	found := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		found[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range retentionIndexes {
		if !found[name] {
			t.Errorf("retention index %q is missing", name)
		}
	}
}
