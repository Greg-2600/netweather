package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// TestTargetStatesReadsTheNarrowBoardProjection locks in the contract the live
// SSE delta path relies on: every enabled target appears exactly once, a
// target with no row for the requested vantage reads as unknown/never probed,
// and the state belongs to that vantage rather than leaking across vantages.
func TestTargetStatesReadsTheNarrowBoardProjection(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()

	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	targets := []store.Target{
		{ID: "alpha", Host: "alpha.example", Port: 443, Probe: "http", Name: "Alpha", Class: "service", Tier: 2, IntervalS: 300},
		{ID: "beta", Host: "beta.example", Port: 443, Probe: "http", Name: "Beta", Class: "country", Tier: 3, IntervalS: 120},
		{ID: "disabled", Host: "off.example", Port: 443, Probe: "http", Name: "Off", Class: "service", Tier: 2, IntervalS: 300},
	}
	for _, target := range targets {
		if err := s.UpsertTarget(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DisableTarget(ctx, "disabled"); err != nil {
		t.Fatal(err)
	}

	// alpha has a local history: it went up and later down. A service target
	// needs three consecutive failures, so the current since is the third down
	// probe while last_up stays at the earlier up observation.
	up := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	down := up.Add(5 * time.Minute)
	confirmedDown := down.Add(10 * time.Minute)
	if err := s.Record(ctx, []store.Probe{
		{TargetID: "alpha", VantageID: "local", TS: up, State: state.Up, Stage: "http", Confidence: "high"},
		{TargetID: "alpha", VantageID: "local", TS: down, State: state.Down, Stage: "http", Confidence: "high"},
		{TargetID: "alpha", VantageID: "local", TS: down.Add(5 * time.Minute), State: state.Down, Stage: "http", Confidence: "high"},
		{TargetID: "alpha", VantageID: "local", TS: confirmedDown, State: state.Down, Stage: "http", Confidence: "high"},
		// The disabled target keeps a current row; the enabled filter, not the
		// absence of state, is what must hide it.
		{TargetID: "disabled", VantageID: "local", TS: up, State: state.Up, Stage: "http", Confidence: "high"},
	}); err != nil {
		t.Fatal(err)
	}
	// beta has only a Tor row, so the local read must not borrow it.
	if err := s.Record(ctx, []store.Probe{
		{TargetID: "beta", VantageID: "tor-us", TS: down, State: state.Up, Stage: "http", Confidence: "high"},
	}); err != nil {
		t.Fatal(err)
	}

	byID := func(t *testing.T, vantage string) map[string]store.StateRow {
		t.Helper()
		rows, err := s.TargetStates(ctx, vantage)
		if err != nil {
			t.Fatalf("TargetStates(%s): %v", vantage, err)
		}
		out := make(map[string]store.StateRow, len(rows))
		for _, row := range rows {
			out[row.ID] = row
		}
		return out
	}

	local := byID(t, "local")
	if len(local) != 2 {
		t.Fatalf("local rows = %d, want 2 enabled targets: %+v", len(local), local)
	}
	if _, ok := local["disabled"]; ok {
		t.Fatal("a disabled target was returned")
	}
	alpha := local["alpha"]
	if alpha.Host != "alpha.example" || alpha.Name != "Alpha" || alpha.State != state.Down {
		t.Errorf("alpha identity/state = %+v", alpha)
	}
	if !alpha.Since.Equal(confirmedDown) {
		t.Errorf("alpha since = %v, want %v", alpha.Since, confirmedDown)
	}
	if !alpha.LastUp.Equal(up) {
		t.Errorf("alpha last up = %v, want %v", alpha.LastUp, up)
	}
	if !alpha.Probed {
		t.Error("alpha should be marked probed")
	}
	beta := local["beta"]
	if beta.State != state.Unknown || beta.Probed || !beta.Since.IsZero() || !beta.LastUp.IsZero() {
		t.Errorf("beta local = %+v, want unknown and never probed", beta)
	}

	tor := byID(t, "tor-us")
	if len(tor) != 2 {
		t.Fatalf("tor rows = %d, want 2 enabled targets: %+v", len(tor), tor)
	}
	if got := tor["alpha"]; got.State != state.Unknown || got.Probed {
		t.Errorf("alpha tor = %+v, want unknown and not probed there", got)
	}
	if got := tor["beta"]; got.State != state.Up || !got.Probed || !got.Since.Equal(down) {
		t.Errorf("beta tor = %+v", got)
	}
}
