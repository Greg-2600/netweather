package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/bytecap"
	"github.com/Greg-2600/netweather/internal/config"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestConfiguredCorridorPlansCoversConfigAndFallbacks(t *testing.T) {
	resolve := newCorridorVantageResolver([]torSpec{{Country: "US", ID: "tor-us"}}, nil).resolve
	lg := coverageLogger()

	if got := corridorPlansFor(nil, resolve); got != nil {
		t.Fatalf("plans from a nil config = %+v, want nil", got)
	}

	t.Run("configured", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "targets.yaml")
		body := `version: 1
corridors:
  - id: nyc-lon
    from: NYC
    to: LON
    via: tor:US
    endpoints: ["us.example:443", "uk.example:443"]
  - id: local
    from: A
    to: B
    endpoints: ["near.example:443", "far.example:443"]
`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", path)

		plans := configuredCorridorPlans(lg, resolve).CorridorPlans(context.Background())
		if len(plans) != 2 {
			t.Fatalf("plans = %+v, want both configured corridors", plans)
		}
		nyc, ok := plans["nyc-lon"]
		if !ok || nyc.Vantage != "tor:US" {
			t.Fatalf("tor plan = %+v, want the pinned US vantage", nyc)
		}
		if nyc.Series != "tor:US|us.example:443,uk.example:443" {
			t.Fatalf("tor series = %q", nyc.Series)
		}
		if local := plans["local"]; local.Vantage != "direct" || len(local.Endpoints) != 2 {
			t.Fatalf("direct plan = %+v", local)
		}
	})

	t.Run("missing config", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))

		if got := configuredCorridorPlans(lg, resolve).CorridorPlans(context.Background()); got != nil {
			t.Fatalf("plans from a missing config = %+v, want nil", got)
		}
		if got := configuredCorridorPlans(nil, resolve).CorridorPlans(context.Background()); got != nil {
			t.Fatalf("plans from a missing config without a logger = %+v, want nil", got)
		}
	})

	t.Run("empty seed", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", "")
		t.Setenv("NETWEATHER_SEED", "none")

		if got := configuredCorridorPlans(lg, resolve).CorridorPlans(context.Background()); len(got) != 0 {
			t.Fatalf("plans with an empty seed = %+v, want none", got)
		}
	})
}

func TestCorridorProberSetBuildsOnlyUsableVantages(t *testing.T) {
	direct := corridorTestProber{near: "127.0.0.1:443"}
	underBudget := bytecap.New(1)
	set := newCorridorProberSet(direct, []torSpec{
		{Country: "", Socks: "127.0.0.1:9050", ID: "unpinned"},
		{Country: "US", Socks: "127.0.0.1:9050", ID: "tor-us"},
		{Country: "DE", Socks: "not-a-host-port", ID: "tor-de"},
		{Country: "ZA", Socks: "127.0.0.1:9050", ID: "tor-za"},
	}, []*bytecap.Budget{nil, underBudget, bytecap.New(1)}, coverageLogger())

	// An unpinned spec, a nil budget, an unparseable SOCKS address, and a spec
	// without a matching budget must all be skipped rather than half-built.
	if len(set.byVantage) != 1 {
		t.Fatalf("vantages = %+v, want only the usable US exit", set.byVantage)
	}
	for vantage, prober := range set.byVantage {
		if vantage != "tor:US" || prober == nil {
			t.Fatalf("vantage %q = %v, want a US prober", vantage, prober)
		}
	}

	if prober, budgeted := set.proberFor(""); prober == nil || budgeted {
		t.Fatalf("proberFor(\"\") = (%v, %t), want the direct prober", prober, budgeted)
	}
	if prober, budgeted := set.proberFor("direct"); prober == nil || budgeted {
		t.Fatalf("proberFor(direct) = (%v, %t), want the direct prober", prober, budgeted)
	}
	if prober, budgeted := set.proberFor("tor:US"); prober == nil || !budgeted {
		t.Fatalf("proberFor(tor:US) = (%v, %t), want a budgeted prober", prober, budgeted)
	}
	if prober, budgeted := set.proberFor("tor:DE"); prober != nil || budgeted {
		t.Fatalf("proberFor(tor:DE) = (%v, %t), want no prober", prober, budgeted)
	}

	var nilSet *corridorProberSet
	if prober, budgeted := nilSet.proberFor("direct"); prober != nil || budgeted {
		t.Fatalf("nil prober set = (%v, %t), want no prober", prober, budgeted)
	}

	if set.exhausted("tor:US") {
		t.Fatal("an unused budget was reported as exhausted")
	}
	underBudget.Add(1)
	if !set.exhausted("tor:US") {
		t.Fatal("a fully spent budget was not reported as exhausted")
	}
	if set.exhausted("tor:DE") {
		t.Fatal("a vantage without a budget was reported as exhausted")
	}
}

func TestCorridorRotationHookClosesStaleEventsAndSkipsExhaustedBudgets(t *testing.T) {
	ctx := context.Background()
	st := openCoverageStore(t)
	lg := coverageLogger()

	path := filepath.Join(t.TempDir(), "targets.yaml")
	body := `version: 1
corridors:
  - id: tor-us-corridor
    from: A
    to: B
    via: tor:US
    endpoints: ["near.example:443", "far.example:443"]
  - id: direct-corridor
    from: A
    to: C
    endpoints: ["near.example:443", "far.example:443"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CONFIG", path)

	if err := st.UpsertCorridors(ctx, []store.Corridor{
		{ID: "tor-us-corridor", From: "A", To: "B"},
		{ID: "direct-corridor", From: "A", To: "C"},
	}); err != nil {
		t.Fatal(err)
	}
	// The open event has no sample for the current series, so the hook must
	// close it before sampling this turn.
	if err := st.OpenCorridorEvent(ctx, store.CorridorEvent{
		ID: "ce-stale", CorridorID: "tor-us-corridor", Kind: "loss_step",
		StartedAt: time.Now().UTC().Add(-time.Hour), Detail: "stale",
	}); err != nil {
		t.Fatal(err)
	}

	budget := bytecap.New(1)
	budget.Add(1)
	probers := newCorridorProberSet(corridorTestProber{}, []torSpec{
		{Country: "US", Socks: "127.0.0.1:9050", ID: "tor-us"},
	}, []*bytecap.Budget{budget}, lg)
	hook := corridorRotationHook(st, lg,
		newCorridorVantageResolver([]torSpec{{Country: "US", ID: "tor-us"}}, lg).resolve,
		probers, nil)

	// A cancelled turn and a missing config are both no-ops, not failures.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	hook(cancelled, "US")
	t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	hook(ctx, "US")

	t.Setenv("NETWEATHER_CONFIG", path)
	hook(ctx, "US")

	statuses, err := st.CorridorStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.Corridor.ID == "tor-us-corridor" && status.Open != nil {
			t.Fatalf("stale event still open after rotation: %+v", status.Open)
		}
	}
	events, err := st.CorridorEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != "ce-stale" || events[0].EndedAt.IsZero() {
		t.Fatalf("events = %+v, want the stale event closed", events)
	}
}

func TestConfiguredCorridorPlansResolveIsAppliedToEveryCorridor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "targets.yaml")
	body := `version: 1
corridors:
  - id: one
    from: A
    to: B
    via: tor:US
    endpoints: ["a.example:443", "b.example:443"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CONFIG", path)

	seen := make([]config.Corridor, 0, 1)
	plans := configuredCorridorPlans(nil, func(c config.Corridor) string {
		seen = append(seen, c)
		return "direct"
	}).CorridorPlans(context.Background())
	if len(seen) != 1 || seen[0].ID != "one" {
		t.Fatalf("resolver saw %+v, want the configured corridor", seen)
	}
	if plan := plans["one"]; plan.Vantage != "direct" {
		t.Fatalf("plan = %+v, want the resolver answer", plan)
	}
}
