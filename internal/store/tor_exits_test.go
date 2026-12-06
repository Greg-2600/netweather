package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestTorExitsReportsCountryCountsAndLastSeen(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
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
	// One of tor-de's targets is unmeasurable there, so the footer can say so
	// without counting it as a visible target on a different exit.
	setVantageMeasurability(t, path, "tor-de", "t2", "unmeasurable")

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
	if de.Country != "DE" || de.Targets != 2 || de.Unmeasurable != 1 || !de.LastSeen.Equal(later) {
		t.Errorf("tor-de = %+v", de)
	}
	if jp := byID["tor-jp"]; jp.Country != "JP" || jp.Targets != 0 || jp.Unmeasurable != 0 || !jp.LastSeen.IsZero() {
		t.Errorf("tor-jp = %+v, want registered with no probes", jp)
	}
	if un := byID["tor"]; un.Country != "" {
		t.Errorf("unpinned tor vantage reported country %q", un.Country)
	}
}

func TestDisableUnusedTorVantagesHidesStaleUnpinnedAndKeepsHistory(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	seed(t, s)

	for _, id := range []string{"tor", "tor-us", "remote-eu"} {
		if err := s.EnsureVantage(ctx, id, "socks5", "corroboration"); err != nil {
			t.Fatal(err)
		}
	}

	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := s.Record(ctx, []store.Probe{{
		TargetID: "t1", VantageID: "tor", TS: ts, State: state.Up,
		Stage: "http", Confidence: "high", Detail: "kept history",
	}}); err != nil {
		t.Fatal(err)
	}

	if err := s.DisableUnusedTorVantages(ctx, map[string]bool{"tor-us": true}); err != nil {
		t.Fatal(err)
	}

	exits, err := s.TorExits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0].VantageID != "tor-us" {
		t.Fatalf("exits = %+v, want only tor-us", exits)
	}

	detail, err := s.ProbeDetail(ctx, "t1", "tor")
	if err != nil || detail != "kept history" {
		t.Fatalf("probe history on tor = (%q, %v), want kept history", detail, err)
	}
	if got := vantageEnabled(t, path, "tor"); got != 0 {
		t.Fatalf("tor enabled = %d, want 0", got)
	}
}

func TestEnsureVantageReenablesADisabledTorVantage(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	for _, id := range []string{"tor", "tor-us"} {
		if err := s.EnsureVantage(ctx, id, "socks5", "corroboration"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DisableUnusedTorVantages(ctx, map[string]bool{"tor-us": true}); err != nil {
		t.Fatal(err)
	}
	if got := vantageEnabled(t, path, "tor"); got != 0 {
		t.Fatalf("tor enabled = %d, want 0 before re-enable", got)
	}

	if err := s.EnsureVantage(ctx, "tor", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if got := vantageEnabled(t, path, "tor"); got != 1 {
		t.Fatalf("tor enabled = %d, want 1 after re-enable", got)
	}

	exits, err := s.TorExits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, e := range exits {
		ids[e.VantageID] = true
	}
	if !ids["tor"] || !ids["tor-us"] {
		t.Fatalf("exits = %+v, want tor and tor-us", exits)
	}
}

func TestDisableUnusedTorVantagesLeavesLocalAndRemote(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	seed(t, s)

	for _, id := range []string{"tor", "tor-us", "remote-eu"} {
		if err := s.EnsureVantage(ctx, id, "socks5", "corroboration"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DisableUnusedTorVantages(ctx, map[string]bool{"tor-us": true}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"local", "remote-eu", "tor-us"} {
		if got := vantageEnabled(t, path, id); got != 1 {
			t.Errorf("%s enabled = %d, want 1", id, got)
		}
	}
	if got := vantageEnabled(t, path, "tor"); got != 0 {
		t.Errorf("tor enabled = %d, want 0", got)
	}
}

func vantageEnabled(t *testing.T, path, id string) int {
	t.Helper()

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	var enabled int
	if err := db.QueryRow(`SELECT enabled FROM vantage WHERE id = ?`, id).Scan(&enabled); err != nil {
		t.Fatalf("vantage %q enabled: %v", id, err)
	}
	return enabled
}
