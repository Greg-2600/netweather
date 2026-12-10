package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func lastUpOf(t *testing.T, s *store.Store, id string) time.Time {
	t.Helper()

	rows, err := s.TargetsWithState(context.Background(), "local")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return r.LastUp
		}
	}
	t.Fatalf("target %s not found", id)
	return time.Time{}
}

func TestLastUpTracksTheNewestUpObservation(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	seed(t, s)
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t2", Host: "never.example", Port: 443, Probe: "http", Name: "Never",
		Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	record := func(id string, at time.Time, st state.State) {
		t.Helper()
		p := probeAt(at, st)
		p.TargetID = id
		if err := s.Record(ctx, []store.Probe{p}); err != nil {
			t.Fatal(err)
		}
	}

	record("t1", base, state.Up)
	record("t1", base.Add(time.Minute), state.UpReachability)
	record("t1", base.Add(2*time.Minute), state.Down)
	record("t1", base.Add(3*time.Minute), state.Down)
	record("t2", base, state.Down)

	if got, want := lastUpOf(t, s, "t1"), base.Add(time.Minute); !got.Equal(want) {
		t.Errorf("t1 last up = %v, want %v (down probes must not move it)", got, want)
	}
	if got := lastUpOf(t, s, "t2"); !got.IsZero() {
		t.Errorf("a target never seen up reported %v; want the zero time", got)
	}

	// A late up probe moves it forward, an older one never moves it back.
	record("t2", base.Add(10*time.Minute), state.Up)
	record("t2", base.Add(5*time.Minute), state.Up)
	if got, want := lastUpOf(t, s, "t2"), base.Add(10*time.Minute); !got.Equal(want) {
		t.Errorf("t2 last up = %v, want %v", got, want)
	}
}
