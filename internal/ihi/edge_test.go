package ihi_test

import (
	"math"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestComputeKeepsExactBoundariesAndBreaksWeightTiesByName(t *testing.T) {
	t.Parallel()

	now := at(0)
	index := ihi.Compute([]ihi.Component{
		{Name: "zeta", Weight: 1, Score: 0, At: now.Add(-time.Hour), OK: true, Coverage: 0.5},
		{Name: "alpha", Weight: 1, Score: 100, At: now.Add(-time.Hour), OK: true, Coverage: 0.5},
	}, ihi.Options{Now: now, TTL: time.Hour})

	if index.Score != 50 {
		t.Fatalf("score = %v, want 50", index.Score)
	}
	if len(index.Parts) != 2 || len(index.Dropped) != 0 {
		t.Fatalf("parts = %+v, dropped = %+v, want both exact-boundary components kept", index.Parts, index.Dropped)
	}
	for i, want := range []string{"alpha", "zeta"} {
		if index.Parts[i].Name != want || index.Parts[i].Weight != 0.5 {
			t.Errorf("part[%d] = %+v, want %q with equal weight", i, index.Parts[i], want)
		}
	}
}

func TestComputeHandlesInfiniteScores(t *testing.T) {
	t.Parallel()

	now := at(0)
	index := ihi.Compute([]ihi.Component{
		{Name: "negative infinity", Weight: 1, Score: math.Inf(-1), At: now, OK: true, Coverage: 1},
		{Name: "positive infinity", Weight: 1, Score: math.Inf(1), At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})

	if index.Score != 100 || len(index.Parts) != 1 || index.Parts[0].Name != "positive infinity" {
		t.Fatalf("index = %+v, want positive infinity clamped to 100 and negative infinity dropped", index)
	}
	if len(index.Dropped) != 1 || index.Dropped[0].Name != "negative infinity" || index.Dropped[0].Reason != "no score" {
		t.Fatalf("dropped = %+v, want negative infinity dropped as no score", index.Dropped)
	}
}

func TestBuildHonorsWindowBoundariesAndRejectsContradictoryEvidence(t *testing.T) {
	t.Parallel()

	now := at(0)
	window := time.Hour
	cutoff := now.Add(-window)
	src := &fakeStore{
		coverage: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 10}},
		counts:   map[state.State]int{state.Up: 10},
		events: []store.ExternalEvent{
			{Kind: "outage", Severity: 0.5, EndedAt: cutoff},
			// A recent start does not make this event current when its explicit
			// end time is already outside the window.
			{Kind: "outage", Severity: 1, StartedAt: now, EndedAt: cutoff.Add(-time.Nanosecond)},
			{Kind: "LEAK", Severity: 0.25, ObservedAt: cutoff},
			// Negative severity is malformed and cannot lower the healthy baseline.
			{Kind: "hijack", Severity: -1, ObservedAt: now},
		},
		corridors: []store.CorridorStatus{{Latest: &store.CorridorSample{TS: now}}},
		divergences: []store.DNSDivergenceRecord{
			{TS: cutoff, Verdict: "tamper"},
			{TS: cutoff.Add(-time.Nanosecond), Verdict: "TAMPER"},
			{TS: now, Verdict: "unknown"},
		},
		feeds: healthyFeeds(now),
	}

	index := (&ihi.Builder{
		Store: src, Vantage: "local", Now: func() time.Time { return now }, Window: window,
	}).Build(t.Context())

	scores := make(map[string]float64, len(index.Parts))
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	for name, want := range map[string]float64{
		"External outage severity": 50,
		"BGP stability":            75,
		"Tamper signals":           80,
	} {
		if got := scores[name]; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if len(index.Parts) != 5 || len(index.Dropped) != 0 {
		t.Fatalf("index = %+v, want all five components scored", index)
	}
}
