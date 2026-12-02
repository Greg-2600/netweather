package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestTorExitsReportsCountryCountsAndLastSeen(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	seed(t, s)

	exits, err := s.TorExits(ctx)
	if err != nil || len(exits) != 0 {
		t.Fatalf("no tor vantage = (%v, %v), want none", exits, err)
	}

	for _, id := range []string{"tor-de", "tor-jp", "tor"} {
		if err := s.EnsureVantage(ctx, id, "socks5", "corroboration"); err != nil {
			t.Fatal(err)
		}
	}
	// A remote vantage that is not Tor must not be listed.
	if err := s.EnsureVantage(ctx, "remote-eu", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t2", Host: "united.com", Port: 443, Probe: "http", Name: "United",
		Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	later := first.Add(time.Hour)
	probes := []store.Probe{
		{TargetID: "t1", VantageID: "tor-de", TS: first, State: state.Up, Stage: "http", Confidence: "high"},
		{TargetID: "t2", VantageID: "tor-de", TS: later, State: state.Up, Stage: "http", Confidence: "high"},
		{TargetID: "t1", VantageID: "remote-eu", TS: later, State: state.Up, Stage: "http", Confidence: "high"},
	}
	if err := s.Record(ctx, probes); err != nil {
		t.Fatal(err)
	}

	exits, err = s.TorExits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 3 {
		t.Fatalf("exits = %+v, want tor, tor-de, tor-jp only", exits)
	}
	byID := map[string]store.TorExit{}
	for _, e := range exits {
		byID[e.VantageID] = e
	}
	de := byID["tor-de"]
	if de.Country != "DE" || de.Targets != 2 || !de.LastSeen.Equal(later) {
		t.Errorf("tor-de = %+v", de)
	}
	if jp := byID["tor-jp"]; jp.Country != "JP" || jp.Targets != 0 || !jp.LastSeen.IsZero() {
		t.Errorf("tor-jp = %+v, want registered with no probes", jp)
	}
	if un := byID["tor"]; un.Country != "" {
		t.Errorf("unpinned tor vantage reported country %q", un.Country)
	}
}
