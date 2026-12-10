package main

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/selfcheck"
	"github.com/Greg-2600/netweather/internal/store"
)

func openMaintenanceStore(t *testing.T) *store.Store {
	t.Helper()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "maintenance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// runMaintenanceUntil starts the loop and cancels it once done reports the work
// under test has landed. The loop runs once before it waits for its ticker, so
// polling the store keeps the test fast without a sleep-based deadline.
func runMaintenanceUntil(t *testing.T, st *store.Store, lg *logging.Logger, self *selfcheck.Runner, gate *selfcheck.Gate, scopes *logging.Scopes, done func() bool) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		maintenanceLoop(ctx, st, lg, self, gate, scopes)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			cancel()
			<-finished
			t.Fatal("maintenance loop did not finish its first run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("maintenance loop did not stop after cancellation")
	}
}

func TestMaintenanceLoopRecordsChecksAndVantageChange(t *testing.T) {
	ctx := context.Background()
	st := openMaintenanceStore(t)

	previousAt := time.Now().UTC().Add(-time.Hour)
	for _, c := range []store.SelfCheck{
		{TS: previousAt, Check: "egress-ip", OK: true, Value: "203.0.113.9,AS64500,US"},
		{TS: previousAt, Check: "resolver-identity", OK: true, Value: "192.0.2.1"},
	} {
		if err := st.RecordSelfCheck(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	runner := &selfcheck.Runner{Checks: []selfcheck.Check{
		{Name: "clock", Run: func(context.Context) (bool, string, string, error) {
			return false, "", "clock is skewed", nil
		}},
		{Name: "resolver-identity", Run: func(context.Context) (bool, string, string, error) {
			return true, "192.0.2.2", "", nil
		}},
		{Name: "egress-ip", Run: func(context.Context) (bool, string, string, error) {
			return true, "203.0.113.10", "", nil
		}},
	}}
	gate := selfcheck.NewGate()

	lg, err := logging.New(logging.DefaultConfig(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })

	scopes := logging.NewScopes("")
	scopes.SetClock(func() time.Time { return time.Now().Add(-2 * time.Hour) })
	if _, err := scopes.Add(logging.Scope{Target: "example.com", Level: "debug"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	scopes.SetClock(time.Now)
	lg.UseScopes(scopes)

	runMaintenanceUntil(t, st, lg, runner, gate, scopes, func() bool {
		_, ok, err := st.LatestVantageChange(ctx)
		return err == nil && ok
	})

	change, ok, err := st.LatestVantageChange(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || change.Previous != "203.0.113.9,AS64500,US" || change.Current != "203.0.113.10" {
		t.Fatalf("vantage change = %+v, ok=%t", change, ok)
	}

	latest, err := st.LatestSelfChecks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	values := make(map[string]store.SelfCheck, len(latest))
	for _, c := range latest {
		values[c.Check] = c
	}
	if got := values["egress-ip"].Value; got != "203.0.113.10" {
		t.Fatalf("recorded egress-ip = %q", got)
	}
	if got := values["resolver-identity"].Value; got != "192.0.2.2" {
		t.Fatalf("recorded resolver-identity = %q", got)
	}
	if clock, ok := values["clock"]; !ok || clock.OK {
		t.Fatalf("recorded clock = %+v, ok=%t", clock, ok)
	}
	if !gate.Blocked("clock") {
		t.Fatal("the failed clock check was not exposed through the gate")
	}
	if scopes.Active() {
		t.Fatal("the expired debug scope was not pruned")
	}
}

func TestMaintenanceLoopToleratesMissingChecksAndStoreErrors(t *testing.T) {
	ctx := context.Background()
	st := openMaintenanceStore(t)

	lg, err := logging.New(logging.DefaultConfig(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })

	// A cancelled loop still does its first pass; nil checks and scopes are the
	// documented "not configured" state, not a reason to skip maintenance.
	loopCtx, cancel := context.WithCancel(ctx)
	cancel()
	maintenanceLoop(loopCtx, st, lg, nil, nil, nil)

	scopes := logging.NewScopes("")
	scopes.SetClock(func() time.Time { return time.Now().Add(-2 * time.Hour) })
	if _, err := scopes.Add(logging.Scope{Target: "example.com", Level: "debug"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	scopes.SetClock(time.Now)
	maintenanceLoop(loopCtx, st, lg, nil, nil, scopes)

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	runner := &selfcheck.Runner{Checks: []selfcheck.Check{
		{Name: "egress-ip", Run: func(context.Context) (bool, string, string, error) {
			return true, "203.0.113.10", "", nil
		}},
	}}
	maintenanceLoop(loopCtx, st, lg, runner, selfcheck.NewGate(), nil)
}
