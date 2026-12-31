package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// TestAnomaliesEmptyWindows covers listing anomalies on an empty store or
// when no anomalies match, verifying that it returns an empty slice without error.
func TestAnomaliesEmptyWindows(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()

	anomalies, err := s.Anomalies(ctx, 10)
	if err != nil {
		t.Fatalf("Anomalies on empty store error: %v", err)
	}
	if len(anomalies) != 0 {
		t.Fatalf("Anomalies on empty store len = %d, want 0", len(anomalies))
	}
}

// TestAnomaliesOverlappingAndOrdering covers anomalies recorded at the same time
// (overlapping timestamps) and verifies that ordering is deterministic and newest first
// (ordered primarily by ts DESC, and secondarily by id DESC).
func TestAnomaliesOverlappingAndOrdering(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Record multiple anomalies with identical timestamps (overlapping) and different IDs/scopes.
	a1 := store.Anomaly{
		TS:         base,
		Scope:      "sector",
		ScopeValue: "tech",
		Kind:       "latency",
		Observed:   1.2,
		Baseline:   0.5,
		MAD:        0.1,
		Sigma:      7.0,
		Buckets:    5,
		IncidentID: "",
	}
	a2 := store.Anomaly{
		TS:         base,
		Scope:      "country",
		ScopeValue: "US",
		Kind:       "availability",
		Observed:   0.3,
		Baseline:   0.9,
		MAD:        0.05,
		Sigma:      12.0,
		Buckets:    5,
		IncidentID: "inc-overlap",
	}
	a3 := store.Anomaly{
		TS:         base.Add(10 * time.Minute),
		Scope:      "global",
		ScopeValue: "",
		Kind:       "drop",
		Observed:   0.1,
		Baseline:   0.95,
		MAD:        0.02,
		Sigma:      20.0,
		Buckets:    2,
		IncidentID: "",
	}

	if err := s.RecordAnomaly(ctx, a1); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAnomaly(ctx, a2); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAnomaly(ctx, a3); err != nil {
		t.Fatal(err)
	}

	got, err := s.Anomalies(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("Anomalies count = %d, want 3", len(got))
	}

	// Newest first: a3 (ts + 10m) should be first.
	if got[0].Scope != "global" || !got[0].TS.Equal(a3.TS) {
		t.Fatalf("First anomaly = %+v, want global at +10m", got[0])
	}

	// For a1 and a2 with the same timestamp, id DESC means the later-inserted (a2) comes first.
	if got[1].Scope != "country" || got[1].ScopeValue != "US" {
		t.Fatalf("Second anomaly = %+v, want US country anomaly (inserted second)", got[1])
	}
	if got[2].Scope != "sector" || got[2].ScopeValue != "tech" {
		t.Fatalf("Third anomaly = %+v, want tech sector anomaly (inserted first)", got[2])
	}
}

// TestAnomaliesLimitBoundaries covers various limit parameters passed to Anomalies,
// including zero/negative limits (which default to 50), limits smaller than the result set,
// and limits larger than the result set.
func TestAnomaliesLimitBoundaries(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Record 3 anomalies at different timestamps.
	for i := 0; i < 3; i++ {
		a := store.Anomaly{
			TS:         base.Add(time.Duration(i) * time.Minute),
			Scope:      "service",
			ScopeValue: string(rune('a' + i)),
			Kind:       "test",
			Observed:   float64(i),
			Baseline:   1.0,
			MAD:        0.1,
			Sigma:      3.0,
			Buckets:    1,
		}
		if err := s.RecordAnomaly(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	// Limit 1
	limited1, err := s.Anomalies(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited1) != 1 {
		t.Fatalf("Limit 1 len = %d, want 1", len(limited1))
	}
	// Newest should be index 2 (+2 minutes)
	if limited1[0].ScopeValue != "c" {
		t.Fatalf("Limit 1 first = %+v, want scope value 'c'", limited1[0])
	}

	// Limit 0 (should default to 50 or return all when total is less than 50)
	defaultLimit, err := s.Anomalies(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultLimit) != 3 {
		t.Fatalf("Limit 0 len = %d, want 3", len(defaultLimit))
	}

	// Negative limit (should default to 50)
	negLimit, err := s.Anomalies(ctx, -5)
	if err != nil {
		t.Fatal(err)
	}
	if len(negLimit) != 3 {
		t.Fatalf("Negative limit len = %d, want 3", len(negLimit))
	}

	// Limit larger than total (e.g., 100)
	largeLimit, err := s.Anomalies(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(largeLimit) != 3 {
		t.Fatalf("Large limit len = %d, want 3", len(largeLimit))
	}
}
