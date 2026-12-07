package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// openVantageBench builds the fleet the targets list reads: 1000 targets, each
// with a primary and two corroborating vantages, so both the old per-target
// loop and the fleet-wide query see production-shaped rows.
func openVantageBench(b *testing.B) (*store.Store, []string) {
	b.Helper()

	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(b.TempDir(), "vantage-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })

	vantages := []string{"local", "tor-us", "tor-de"}
	for _, v := range vantages {
		role := "corroboration"
		if v == "local" {
			role = "primary"
		}
		if err := s.EnsureVantage(ctx, v, "direct", role); err != nil {
			b.Fatal(err)
		}
	}

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	ids := make([]string, 0, 1000)
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("t%04d", i)
		ids = append(ids, id)
		if err := s.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example.com", Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			b.Fatal(err)
		}
		probes := make([]store.Probe, 0, len(vantages))
		for _, v := range vantages {
			probes = append(probes, store.Probe{
				TargetID: id, VantageID: v, TS: at, State: state.Up,
				Stage: "http", Confidence: "high",
			})
		}
		if err := s.Record(ctx, probes); err != nil {
			b.Fatal(err)
		}
	}
	return s, ids
}

// BenchmarkTargetVantagesPerTarget measures the old shape of the targets list:
// one query per target. It remains here as the comparison for
// BenchmarkAllTargetVantages.
func BenchmarkTargetVantagesPerTarget(b *testing.B) {
	s, ids := openVantageBench(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, id := range ids {
			if _, err := s.TargetVantages(ctx, id); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkAllTargetVantages measures the fleet-wide read the targets list now
// uses: one query for every target and vantage.
func BenchmarkAllTargetVantages(b *testing.B) {
	s, _ := openVantageBench(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.AllTargetVantages(ctx); err != nil {
			b.Fatal(err)
		}
	}
}
