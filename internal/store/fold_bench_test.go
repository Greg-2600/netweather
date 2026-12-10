package store_test

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// openFoldBench prepares a database with the full 48-hour 5-minute source the
// maintenance fold reads in production: 16 targets, one vantage, twelve
// buckets per hour. It then runs Fold once so the benchmark measures the
// steady-state ten-minute pass rather than the startup self-heal.
func openFoldBench(b *testing.B) (*store.Store, time.Time) {
	b.Helper()

	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(b.TempDir(), "fold-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })

	now := time.Date(2026, 11, 17, 12, 30, 0, 0, time.UTC)
	hourNow := now.UTC().Truncate(time.Hour)
	for i := 1; i <= 48; i++ {
		hour := hourNow.Add(-time.Duration(i) * time.Hour)
		for t := 0; t < 16; t++ {
			target := "t" + strconv.Itoa(t)
			for b5 := 0; b5 < 12; b5++ {
				at := hour.Add(time.Duration(b5) * 5 * time.Minute)
				if err := store.UpsertRollup5mForTest(ctx, s, target, "local", at, 1); err != nil {
					b.Fatal(err)
				}
			}
		}
	}

	// Establish the in-process watermark: this is the startup self-heal pass.
	if _, err := s.Fold(ctx, now); err != nil {
		b.Fatal(err)
	}
	return s, now
}

// BenchmarkFoldSteadyState measures one maintenance fold after the initial
// self-heal. Only the just-closed hour (and anything that closed since the
// previous call) can have changed, so the steady-state pass should not touch
// the whole 48-hour window again.
func BenchmarkFoldSteadyState(b *testing.B) {
	s, now := openFoldBench(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Fold(ctx, now); err != nil {
			b.Fatal(err)
		}
	}
}
