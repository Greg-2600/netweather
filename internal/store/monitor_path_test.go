package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestReferenceGuardDecision(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   store.MonitorPathEvidence
		want bool
	}{
		{
			name: "not enough references",
			in:   store.MonitorPathEvidence{ReferenceTotal: 2, ReferenceFailing: 2, TorTotal: 10, TorAlive: 10},
			want: false,
		},
		{
			name: "references fine",
			in:   store.MonitorPathEvidence{ReferenceTotal: 3, ReferenceFailing: 1, TorTotal: 10, TorAlive: 10},
			want: false,
		},
		{
			name: "references failing and Tor alive",
			in:   store.MonitorPathEvidence{ReferenceTotal: 3, ReferenceFailing: 2, TorTotal: 5, TorAlive: 3},
			want: true,
		},
		{
			name: "references failing and no Tor",
			in:   store.MonitorPathEvidence{ReferenceTotal: 3, ReferenceFailing: 3},
			want: false,
		},
		{
			name: "references failing and Tor dead",
			in:   store.MonitorPathEvidence{ReferenceTotal: 3, ReferenceFailing: 3, TorTotal: 10, TorAlive: 4},
			want: false,
		},
		{
			name: "two thirds is exactly enough",
			in:   store.MonitorPathEvidence{ReferenceTotal: 6, ReferenceFailing: 4, TorTotal: 6, TorAlive: 3},
			want: true,
		},
		{
			name: "just under two thirds is not enough",
			in:   store.MonitorPathEvidence{ReferenceTotal: 6, ReferenceFailing: 3, TorTotal: 6, TorAlive: 6},
			want: false,
		},
		{
			name: "too few fresh Tor rows",
			in:   store.MonitorPathEvidence{ReferenceTotal: 3, ReferenceFailing: 3, TorTotal: 4, TorAlive: 4},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := store.ReferenceGuard(tc.in); got != tc.want {
				t.Fatalf("ReferenceGuard(%+v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestMonitorPathEvidenceReadsReferencesAndFreshTor(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-1", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"ref1", "ref2", "ref3"} {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example", Port: 443, Probe: "http",
			Name: id, Class: "reference", Tier: 0, IntervalS: 30,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Record(ctx, []store.Probe{{
			TargetID: id, VantageID: "local", TS: base, State: state.Down,
			Stage: "http", Confidence: "high",
		}}); err != nil {
			t.Fatal(err)
		}
	}

	for _, id := range []string{"tor1", "tor2", "tor3", "tor4", "tor5"} {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example", Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Record(ctx, []store.Probe{{
			TargetID: id, VantageID: "tor-1", TS: base.Add(-time.Minute), State: state.Up,
			Stage: "http", Confidence: "high",
		}}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.MonitorPathEvidence(ctx, "local", base)
	if err != nil {
		t.Fatal(err)
	}
	want := store.MonitorPathEvidence{
		ReferenceTotal: 3, ReferenceFailing: 3, TorTotal: 5, TorAlive: 5,
	}
	if got != want {
		t.Fatalf("evidence = %+v, want %+v", got, want)
	}
	if !store.ReferenceGuard(got) {
		t.Fatal("the guard did not trigger with failing references and live Tor")
	}

	// Tor rows older than fifteen minutes are not evidence of life.
	stale, err := s.MonitorPathEvidence(ctx, "local", base.Add(16*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if stale.TorTotal != 0 || stale.TorAlive != 0 {
		t.Fatalf("stale Tor evidence = %+v, want no fresh rows", stale)
	}
	if store.ReferenceGuard(stale) {
		t.Fatal("a stale Tor vantage kept the guard alive")
	}
}

func TestMonitorPathEvidenceFailsOnAReadError(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MonitorPathEvidence(context.Background(), "local", time.Now()); err == nil {
		t.Fatal("a closed store did not return a read error")
	}
}
