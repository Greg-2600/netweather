package agent_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/store"
)

// benchSink discards the first (priming) batch and every later one. The
// scheduler benchmark is about the per-tick due-list cost, not the store.
type benchSink struct{}

func (benchSink) Record(context.Context, []store.Probe) error { return nil }

// benchRunner returns a fixed result without recording per-target work.
type benchRunner struct{}

func (benchRunner) Run(context.Context, agent.Target) probe.Result {
	return probe.Result{Status: http.StatusOK}
}

// idleAgent builds the shipped 2000-target fleet and primes it so no target is
// due at the returned clock.
func idleAgent(tb testing.TB) *agent.Agent {
	tb.Helper()

	const fleet = 2000
	targets := make([]agent.Target, 0, fleet)
	for i := 0; i < fleet; i++ {
		id := "t" + strconv.Itoa(i)
		targets = append(targets, target(id, id+".example.com"))
	}

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	a := agent.New(targets, benchRunner{}, benchSink{})
	a.Now = at(now)
	a.Rand = func() float64 { return 0.5 }

	// The first Step lays out first runs across the first interval, then the
	// loop reports no due targets at the same instant.
	if _, err := a.Step(context.Background()); err != nil {
		tb.Fatalf("prime Step: %v", err)
	}
	return a
}

// BenchmarkStepNoDue measures the idle tick: probeLoop calls Step once a second
// with the shipped 2000-target cap, and normally no target is due. The cost
// here should be proportional to the due work, not to the fleet size.
func BenchmarkStepNoDue(b *testing.B) {
	a := idleAgent(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ran, err := a.Step(context.Background())
		if err != nil {
			b.Fatalf("Step: %v", err)
		}
		if ran != 0 {
			b.Fatalf("ran = %d, want an idle tick", ran)
		}
	}
}

// TestStepNoDueDoesNotAllocate guards the idle-tick regression: the due list
// used to be preallocated to the whole fleet, so every second allocated and
// zeroed a slice large enough for 2000 targets even when none were due.
func TestStepNoDueDoesNotAllocate(t *testing.T) {
	a := idleAgent(t)

	allocs := testing.AllocsPerRun(100, func() {
		ran, err := a.Step(context.Background())
		if err != nil {
			t.Fatalf("Step: %v", err)
		}
		if ran != 0 {
			t.Fatalf("ran = %d, want an idle tick", ran)
		}
	})
	if allocs >= 2 {
		t.Fatalf("idle Step allocated %.0f times, want fewer than 2", allocs)
	}
}
