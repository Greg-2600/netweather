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
