package store_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/store"
)

func openScopeBench(b *testing.B) (*store.Store, time.Time) {
	b.Helper()

	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(b.TempDir(), "scope-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })

	// The full 28-week hourly window production keeps, so the benchmark
	// measures the anomaly evaluator's read against a realistic table.
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	from := at.UTC().AddDate(0, 0, -7*baseline.Window).Truncate(time.Hour)
	for ts := from; !ts.After(at); ts = ts.Add(time.Hour) {
		if err := store.InsertScopeSampleForTest(ctx, s, "global", "", ts, 0.99, 0.98); err != nil {
			b.Fatal(err)
		}
	}
	return s, at
}

// BenchmarkScopeBaselines measures the two reads the anomaly evaluator makes
// for every scope on its five-minute pass.
func BenchmarkScopeBaselines(b *testing.B) {
	s, at := openScopeBench(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ScopeHistory(context.Background(), "global", "", at); err != nil {
			b.Fatal(err)
		}
		if _, err := s.ScopeCoverageHistory(context.Background(), "global", "", at); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkScopeHistoryOnly isolates the single read so the effect is visible
// without the second query.
func BenchmarkScopeHistoryOnly(b *testing.B) {
	s, at := openScopeBench(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ScopeHistory(context.Background(), "global", "", at); err != nil {
			b.Fatal(err)
		}
	}
}
