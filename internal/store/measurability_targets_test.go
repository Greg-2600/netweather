package store_test

import (
	"context"
	"testing"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestUnmeasurableTargetsIsPerVantage(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	for _, id := range []string{"tor-wall", "local-wall", "clear"} {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example", Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	setVantageMeasurability(t, path, "tor-us", "tor-wall", "unmeasurable")
	setVantageMeasurability(t, path, "local", "local-wall", "unmeasurable")

	tor, err := s.UnmeasurableTargets(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if len(tor) != 1 {
		t.Fatalf("tor unmeasurable = %v, want only tor-wall", tor)
	}
	if _, ok := tor["tor-wall"]; !ok {
		t.Fatalf("tor unmeasurable = %v, want tor-wall", tor)
	}

	local, err := s.UnmeasurableTargets(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if len(local) != 1 {
		t.Fatalf("local unmeasurable = %v, want only local-wall", local)
	}
	if _, ok := local["local-wall"]; !ok {
		t.Fatalf("local unmeasurable = %v, want local-wall", local)
	}

	empty, err := s.UnmeasurableTargets(ctx, "tor-jp")
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("a vantage with no rows returned %v, want nothing", empty)
	}
}
