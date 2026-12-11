package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/store"
)

// insertWeek writes one global hour-of-week sample at the week offset from at.
func insertWeek(t *testing.T, s *store.Store, at time.Time, weeksAgo int, health float64) {
	t.Helper()

	if err := store.InsertScopeSampleForTest(context.Background(), s, "global", "",
		at.AddDate(0, 0, -7*weeksAgo), health, health); err != nil {
		t.Fatal(err)
	}
}

// TestScopeHistoryReturnsTheOldestWindowSampleAfterGaps pins the boundary of
// the 28-week read. The SQL asks for Window+1 exact buckets because the range
// used to include the sample exactly 28 weeks ago; when a newer week is
// missing, that oldest sample is still part of the last 28 and must be kept.
func TestScopeHistoryReturnsTheOldestWindowSampleAfterGaps(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// The oldest boundary week is 0, every other present week is 1. Week 27 is
	// deliberately absent, so a query that only asked for the last 28 weeks
	// would return 27 samples and lose the oldest row instead of trimming it.
	insertWeek(t, s, at, baseline.Window, 0)
	for i := baseline.Window - 2; i >= 0; i-- {
		insertWeek(t, s, at, i, 1)
	}

	history, err := s.ScopeHistory(context.Background(), "global", "", at)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != baseline.Window {
		t.Fatalf("history = %v, want %d samples", history, baseline.Window)
	}
	if history[0] != 0 {
		t.Fatalf("oldest sample = %v, want the 0 boundary week kept after a gap", history[0])
	}
	for i, sample := range history[1:] {
		if sample != 1 {
			t.Fatalf("history[%d] = %v, want the 1 week", i+1, sample)
		}
	}
}

// TestScopeHistoryKeepsOnlyTheMatchingHourOfWeek guards the SQL filter: a
// neighbouring hour must never leak into the baseline.
func TestScopeHistoryKeepsOnlyTheMatchingHourOfWeek(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	for _, offset := range []time.Duration{0, -time.Hour, -7 * 24 * time.Hour, -7*24*time.Hour - time.Hour} {
		health := 1.0
		if offset == -time.Hour || offset == -7*24*time.Hour-time.Hour {
			health = 0
		}
		if err := store.InsertScopeSampleForTest(context.Background(), s, "global", "",
			at.Add(offset), health, health); err != nil {
			t.Fatal(err)
		}
	}

	history, err := s.ScopeHistory(context.Background(), "global", "", at)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0] != 1 || history[1] != 1 {
		t.Fatalf("history = %v, want only the two matching 1 samples", history)
	}
}

// TestScopeBaselineCountsMatchesTheHourOfWeekWindow pins the one-query count
// the board uses for per-group learning notes. A neighbouring hour and a
// different scope must not count, and a full window plus the extra boundary
// bucket reads as Window, the same cap ScopeHistory applies.
func TestScopeBaselineCountsMatchesTheHourOfWeekWindow(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	for _, weeks := range []int{0, 1, 2} {
		if err := store.InsertScopeSampleForTest(ctx, s, "sector", "airline", at.AddDate(0, 0, -7*weeks), 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.InsertScopeSampleForTest(ctx, s, "sector", "airline", at.Add(-time.Hour), 0, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= baseline.Window; i++ {
		if err := store.InsertScopeSampleForTest(ctx, s, "sector", "cloud", at.AddDate(0, 0, -7*i), 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.InsertScopeSampleForTest(ctx, s, "country", "US", at, 1, 1); err != nil {
		t.Fatal(err)
	}

	got, err := s.ScopeBaselineCounts(ctx, "sector", at)
	if err != nil {
		t.Fatal(err)
	}
	if got["airline"] != 3 {
		t.Fatalf("airline = %d, want the three matching weeks and not the neighbouring hour", got["airline"])
	}
	if got["cloud"] != baseline.Window {
		t.Fatalf("cloud = %d, want the window cap %d", got["cloud"], baseline.Window)
	}
	if _, ok := got["US"]; ok {
		t.Fatal("a country row leaked into the sector count")
	}
	if _, ok := got["dns"]; ok {
		t.Fatal("a sector with no rows was invented")
	}

	countries, err := s.ScopeBaselineCounts(ctx, "country", at)
	if err != nil {
		t.Fatal(err)
	}
	if len(countries) != 1 || countries["US"] != 1 {
		t.Fatalf("countries = %v, want only US", countries)
	}

	if _, err := s.ScopeBaselineCounts(ctx, "cdn", at); err == nil {
		t.Fatal("an unknown scope was accepted")
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.ScopeBaselineCounts(cancelled, "sector", at); err == nil {
		t.Fatal("a cancelled read succeeded")
	}
}
