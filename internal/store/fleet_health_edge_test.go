package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// TestFleetHealthExcludesCalibratedUnmeasurableFromHealthyShare is the
// regression for a blind spot counted as healthy: the calibration can mark a
// target UNMEASURABLE while its last stored state is still UP. The overview
// must trust the calibration, but a fresh BLOCKED target with no calibration
// stays in the judgeable denominator so coverage still shows the blind spot.
func TestFleetHealthExcludesCalibratedUnmeasurableFromHealthyShare(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	specs := []struct {
		id string
		st state.State
	}{
		{"up", state.Up},
		{"wall", state.Up},
		{"blocked", state.Blocked},
	}
	var probes []store.Probe
	for _, spec := range specs {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
			Name: spec.id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
		probes = append(probes, store.Probe{
			TargetID: spec.id, VantageID: "local", TS: now,
			State: spec.st, Stage: "http", Confidence: "high",
		})
	}
	if err := s.Record(ctx, probes); err != nil {
		t.Fatal(err)
	}
	// The wall's last probe was UP, but its rolling calibration says the
	// vantage cannot measure it.
	setVantageMeasurability(t, path, "local", "wall", "unmeasurable")

	got, err := s.FleetHealth(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 3 || got.Unmeasurable != 1 || got.Judged != 1 {
		t.Fatalf("fleet = %+v, want 1 judged and 1 unmeasurable of 3", got)
	}
	if got.Healthy != 1 {
		t.Fatalf("healthy = %v, want only the measurable UP target", got.Healthy)
	}
	// The blocked target is judgeable but not measurable, so the coverage
	// denominator stays 2 while the healthy numerator stays 1.
	if got.Coverage != 0.5 {
		t.Fatalf("coverage = %v, want 0.5", got.Coverage)
	}
	if got.Band || got.Samples != 0 {
		t.Fatalf("band = %+v, want learning with no history", got)
	}
}

// TestFleetHealthEmptyFleetIsAllZeroAndLearning pins the overview of a vantage
// with no targets: every counter is zero, the last probe is the zero time the
// verdict reads as STARTING, and the band stays learning rather than inventing
// a baseline over an empty history. An unregistered vantage must behave the
// same way, because the read never touches the vantage table.
func TestFleetHealthEmptyFleetIsAllZeroAndLearning(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for _, vantage := range []string{"local", "never-seen"} {
		got, err := s.FleetHealth(ctx, vantage, now)
		if err != nil {
			t.Fatalf("FleetHealth(%q): %v", vantage, err)
		}
		if got.Total != 0 || got.Judged != 0 || got.Healthy != 0 ||
			got.Unmeasurable != 0 || got.Coverage != 0 {
			t.Fatalf("fleet(%q) = %+v, want all-zero counters", vantage, got)
		}
		if !got.LastProbe.IsZero() {
			t.Fatalf("last probe(%q) = %v, want the zero time", vantage, got.LastProbe)
		}
		if got.Band || got.Samples != 0 || got.Widened {
			t.Fatalf("band(%q) = %+v, want learning with no samples", vantage, got)
		}
		if got.Window != 28 {
			t.Fatalf("window(%q) = %d, want the documented 28-sample window", vantage, got.Window)
		}
	}
}

// TestFleetHealthSeparatesFreshAndStaleVantagesAtTheBoundary pins the boundary
// between two vantages' observations: a probe exactly at now is the newest
// confirmed observation, a month-old probe is stale but still counted and still
// reported as the last probe (the read has no freshness cutoff), and a target
// the vantage has never probed has no state row at all yet stays in Total and
// judgeable, so its absence shows up as lost coverage rather than a shrunken
// denominator.
func TestFleetHealthSeparatesFreshAndStaleVantagesAtTheBoundary(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "fresh", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "stale", "direct", "corroboration"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example", Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	stale := now.AddDate(0, 0, -30)
	// The fresh vantage probed both targets exactly at now. The stale vantage
	// last probed alpha a month ago and has never seen beta: no target_state
	// row for it.
	if err := s.Record(ctx, []store.Probe{
		{
			TargetID: "alpha", VantageID: "fresh", TS: now,
			State: state.Up, Stage: "http", Confidence: "high",
		},
		{
			TargetID: "beta", VantageID: "fresh", TS: now,
			State: state.Down, Stage: "http", Confidence: "high",
		},
		{
			TargetID: "alpha", VantageID: "stale", TS: stale,
			State: state.Up, Stage: "http", Confidence: "high",
		},
	}); err != nil {
		t.Fatal(err)
	}

	fresh, err := s.FleetHealth(ctx, "fresh", now)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Total != 2 || fresh.Judged != 2 || fresh.Unmeasurable != 0 {
		t.Fatalf("fresh fleet = %+v, want two judged targets", fresh)
	}
	if diff := fresh.Healthy - 0.5; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("fresh healthy = %v, want 0.5 for one up of two judged", fresh.Healthy)
	}
	if fresh.Coverage != 1 {
		t.Fatalf("fresh coverage = %v, want 1", fresh.Coverage)
	}
	if !fresh.LastProbe.Equal(now) {
		t.Fatalf("fresh last probe = %v, want the boundary instant %v", fresh.LastProbe, now)
	}

	staleFleet, err := s.FleetHealth(ctx, "stale", now)
	if err != nil {
		t.Fatal(err)
	}
	if staleFleet.Total != 2 || staleFleet.Unmeasurable != 0 {
		t.Fatalf("stale fleet = %+v, want two targets and none unmeasurable", staleFleet)
	}
	// Beta has no state row for the stale vantage, but it is still judged and
	// still judgeable: the never-probed target is a visible blind spot.
	if staleFleet.Judged != 1 {
		t.Fatalf("stale judged = %d, want only the probed target", staleFleet.Judged)
	}
	if staleFleet.Healthy != 1 {
		t.Fatalf("stale healthy = %v, want the one judged target healthy", staleFleet.Healthy)
	}
	if diff := staleFleet.Coverage - 0.5; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("stale coverage = %v, want 0.5 for the never-probed target", staleFleet.Coverage)
	}
	// A month-old probe is stale, but it is still the newest confirmed
	// observation: the overview reports it rather than the zero time.
	if !staleFleet.LastProbe.Equal(stale) {
		t.Fatalf("stale last probe = %v, want %v", staleFleet.LastProbe, stale)
	}
}

// TestFleetHealthMixedStatesRollUpIntoOneShare pins the rollup of every judged
// state in one fleet: up, up by reachability, and degraded are healthy; down is
// judged but not healthy; blocked and unknown are judgeable blind spots that
// shrink coverage without entering the judged share at all.
func TestFleetHealthMixedStatesRollUpIntoOneShare(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}

	// One probe per target establishes the state without confirmation noise.
	specs := []struct {
		id string
		st state.State
	}{
		{"up", state.Up},
		{"reach", state.UpReachability},
		{"degraded", state.Degraded},
		{"down", state.Down},
		{"blocked", state.Blocked},
		{"unknown", state.Unknown},
	}
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	var probes []store.Probe
	for _, spec := range specs {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
			Name: spec.id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
		probes = append(probes, store.Probe{
			TargetID: spec.id, VantageID: "local", TS: now,
			State: spec.st, Stage: "http", Confidence: "high",
		})
	}
	if err := s.Record(ctx, probes); err != nil {
		t.Fatal(err)
	}

	got, err := s.FleetHealth(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 6 || got.Unmeasurable != 0 {
		t.Fatalf("fleet = %+v, want six targets and none unmeasurable", got)
	}
	if got.Judged != 4 {
		t.Fatalf("judged = %d, want the four states in the judged set", got.Judged)
	}
	if diff := got.Healthy - 0.75; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("healthy = %v, want 0.75 (up, reachability, degraded over up+degraded+down)",
			got.Healthy)
	}
	if diff := got.Coverage - float64(4)/float64(6); diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("coverage = %v, want 4 of 6 judgeable", got.Coverage)
	}
	if !got.LastProbe.Equal(now) {
		t.Fatalf("last probe = %v, want %v", got.LastProbe, now)
	}
}

// requireFleetHealth pins a FleetHealth result against hand-computed values.
// Floats use the same tolerance the other fleet tests use; times compare with
// Equal so the assertion is about the instant, not the representation.
func requireFleetHealth(t *testing.T, got, want store.FleetHealth) {
	t.Helper()

	if got.Total != want.Total || got.Judged != want.Judged ||
		got.Unmeasurable != want.Unmeasurable {
		t.Fatalf("counters = %+v, want %+v", got, want)
	}
	if diff := got.Healthy - want.Healthy; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("healthy = %v, want %v", got.Healthy, want.Healthy)
	}
	if diff := got.Coverage - want.Coverage; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("coverage = %v, want %v", got.Coverage, want.Coverage)
	}
	if !got.LastProbe.Equal(want.LastProbe) {
		t.Fatalf("last probe = %v, want %v", got.LastProbe, want.LastProbe)
	}
	if got.Band != want.Band || got.Samples != want.Samples ||
		got.Window != want.Window || got.Widened != want.Widened ||
		got.Lower != want.Lower || got.Upper != want.Upper {
		t.Fatalf("band = %+v, want %+v", got, want)
	}
}

// TestFleetHealthRollupIsStableAcrossInsertionOrder pins that the overview is
// one aggregate that does not care how the fleet was written: the same fleet
// upserted and probed in ascending versus reversed order must produce identical
// counters, and repeated reads of the same store must not drift.
func TestFleetHealthRollupIsStableAcrossInsertionOrder(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	fleet := []struct {
		id string
		st state.State
		ts time.Time
	}{
		{"alpha", state.Up, now},
		{"beta", state.Down, now.Add(-time.Minute)},
		{"gamma", state.Degraded, now.Add(-2 * time.Minute)},
	}
	// Up and degraded are healthy of the three judged; every target is
	// measurable, so coverage is whole. There is no scope history, so the band
	// is learning.
	want := store.FleetHealth{
		Healthy:   2.0 / 3.0,
		Judged:    3,
		Total:     3,
		LastProbe: now,
		Window:    28,
		Coverage:  1,
	}

	// build seeds the same fleet in the given target order. One probe per
	// target means confirmation never sees a second observation, so the only
	// difference between builds is insertion order. Each build reads the
	// overview twice, so a read that drifts on repetition fails too.
	build := func(t *testing.T, order []int, reverse bool) {
		t.Helper()

		s, _ := openTest(t)
		ctx := context.Background()
		if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
			t.Fatal(err)
		}
		for _, i := range order {
			spec := fleet[i]
			if err := s.UpsertTarget(ctx, store.Target{
				ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
				Name: spec.id, Class: "service", Tier: 2, IntervalS: 300,
			}); err != nil {
				t.Fatal(err)
			}
		}
		probes := make([]store.Probe, 0, len(fleet))
		for _, i := range order {
			spec := fleet[i]
			probes = append(probes, store.Probe{
				TargetID: spec.id, VantageID: "local", TS: spec.ts,
				State: spec.st, Stage: "http", Confidence: "high",
			})
		}
		if reverse {
			for i, j := 0, len(probes)-1; i < j; i, j = i+1, j-1 {
				probes[i], probes[j] = probes[j], probes[i]
			}
		}
		if err := s.Record(ctx, probes); err != nil {
			t.Fatal(err)
		}

		for read := 0; read < 2; read++ {
			got, err := s.FleetHealth(ctx, "local", now)
			if err != nil {
				t.Fatal(err)
			}
			requireFleetHealth(t, got, want)
		}
	}

	build(t, []int{0, 1, 2}, false) // targets a→z, oldest probe first
	build(t, []int{2, 1, 0}, true)  // targets z→a, newest probe first
}
