package agent_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
)

// gateStep is one Blocked call in a scripted gate scenario. tick advances the
// fake clock before the call, so a tick of MonitorPathCacheTTL forces a fresh
// reference read while a zero tick reuses the cached one.
type gateStep struct {
	tick        time.Duration
	resolve     bool
	reference   bool
	wantBlocked bool
	wantEvent   string // "" expects no new log line for this step.
	wantReason  string // substring of the log line when wantEvent is set.
	wantRefCall int    // cumulative number of reference reads after the step.
}

func TestMonitorPathGateBlockedCombinations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		resolve     func() bool
		reference   func() bool
		wantBlocked bool
	}{
		{name: "a gate with no callbacks is never blocked"},
		{
			name:      "a nil resolve check defers to a clear reference guard",
			reference: func() bool { return false },
		},
		{
			name:    "a nil reference guard defers to a clear resolve check",
			resolve: func() bool { return false },
		},
		{
			name:    "a failing resolve check blocks without a reference guard",
			resolve: func() bool { return true }, wantBlocked: true,
		},
		{
			name:      "a failing reference guard blocks without a resolve check",
			reference: func() bool { return true }, wantBlocked: true,
		},
		{
			name:    "both checks failing block the path",
			resolve: func() bool { return true }, reference: func() bool { return true }, wantBlocked: true,
		},
		{
			name:    "both checks clear leave the path open",
			resolve: func() bool { return false }, reference: func() bool { return false },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := &agent.MonitorPathGate{
				Resolve:   tc.resolve,
				Reference: tc.reference,
				Now: func() time.Time {
					return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
				},
			}
			if got := g.Blocked(); got != tc.wantBlocked {
				t.Fatalf("Blocked() = %t, want %t", got, tc.wantBlocked)
			}
		})
	}
}

func TestMonitorPathGateTransitionEventsTable(t *testing.T) {
	t.Parallel()

	const ttl = agent.MonitorPathCacheTTL

	cases := []struct {
		name  string
		steps []gateStep
	}{
		{
			name: "a clear gate logs nothing, clear or recalled",
			steps: []gateStep{
				{wantRefCall: 1},
				{tick: ttl, wantRefCall: 2},
			},
		},
		{
			name: "a resolve failure names the resolve check",
			steps: []gateStep{
				{
					resolve: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "resolve check", wantRefCall: 1,
				},
			},
		},
		{
			name: "a reference failure names the reference guard",
			steps: []gateStep{
				{
					reference: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "reference guard", wantRefCall: 1,
				},
			},
		},
		{
			name: "both failures name both checks",
			steps: []gateStep{
				{
					resolve: true, reference: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "resolve check and reference guard", wantRefCall: 1,
				},
			},
		},
		{
			name: "staying blocked is not a transition",
			steps: []gateStep{
				{
					resolve: true, reference: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "resolve check and reference guard", wantRefCall: 1,
				},
				// The reference result is cached, so the guard is not re-read
				// and the still-blocked path logs nothing new.
				{resolve: true, wantBlocked: true, wantRefCall: 1},
			},
		},
		{
			name: "recovery names the reason that blocked the path",
			steps: []gateStep{
				{
					resolve: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "resolve check", wantRefCall: 1,
				},
				{wantEvent: "monitor_path_recovered", wantReason: "resolve check", wantRefCall: 1},
			},
		},
		{
			name: "a cached reference failure survives a flag flip and recovers on expiry",
			steps: []gateStep{
				{
					reference: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "reference guard", wantRefCall: 1,
				},
				// The callback clears inside the cache window, but the cached
				// failure keeps the path blocked without a new log line.
				{wantBlocked: true, wantRefCall: 1},
				{
					tick: ttl, wantEvent: "monitor_path_recovered",
					wantReason: "reference guard", wantRefCall: 2,
				},
			},
		},
		{
			name: "a reason change while blocked is only named on recovery",
			steps: []gateStep{
				{
					resolve: true, reference: true, wantBlocked: true, wantEvent: "monitor_path_blocked",
					wantReason: "resolve check and reference guard", wantRefCall: 1,
				},
				// A fresh read finds the guard clear, so only the resolve
				// check still blocks and the reason silently narrows.
				{tick: ttl, resolve: true, wantBlocked: true, wantRefCall: 2},
				{wantEvent: "monitor_path_recovered", wantReason: "resolve check", wantRefCall: 2},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
			now := base
			resolveBlocked := false
			referenceBlocked := false
			refCalls := 0

			var buf bytes.Buffer
			g := &agent.MonitorPathGate{
				Resolve:   func() bool { return resolveBlocked },
				Reference: func() bool { refCalls++; return referenceBlocked },
				Now:       func() time.Time { return now },
				Logger:    slog.New(slog.NewTextHandler(&buf, nil)),
			}

			for i, step := range tc.steps {
				resolveBlocked = step.resolve
				referenceBlocked = step.reference
				now = now.Add(step.tick)
				buf.Reset()

				if got := g.Blocked(); got != step.wantBlocked {
					t.Fatalf("step %d Blocked() = %t, want %t", i+1, got, step.wantBlocked)
				}
				if refCalls != step.wantRefCall {
					t.Fatalf("step %d reference calls = %d, want %d", i+1, refCalls, step.wantRefCall)
				}
				logged := buf.String()
				if step.wantEvent == "" {
					if logged != "" {
						t.Fatalf("step %d logged unexpectedly: %s", i+1, logged)
					}
					continue
				}
				if !strings.Contains(logged, step.wantEvent) {
					t.Fatalf("step %d log = %q, want event %q", i+1, logged, step.wantEvent)
				}
				if !strings.Contains(logged, step.wantReason) {
					t.Fatalf("step %d log = %q, want reason %q", i+1, logged, step.wantReason)
				}
			}
		})
	}
}

func TestMonitorPathGateCacheBoundaryTable(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name      string
		elapsed   time.Duration // clock advance between the first and second call.
		wantCalls int
	}{
		{name: "the same instant reuses the first read", elapsed: 0, wantCalls: 1},
		{
			name:    "just inside the cache window reuses the first read",
			elapsed: agent.MonitorPathCacheTTL - time.Nanosecond, wantCalls: 1,
		},
		{
			name:    "a clock step backwards keeps the cached result",
			elapsed: -time.Second, wantCalls: 1,
		},
		{
			name:    "exactly at the expiry re-reads the guard",
			elapsed: agent.MonitorPathCacheTTL, wantCalls: 2,
		},
		{
			name:    "just past the expiry re-reads the guard",
			elapsed: agent.MonitorPathCacheTTL + time.Nanosecond, wantCalls: 2,
		},
		{
			name:    "well past the expiry re-reads the guard",
			elapsed: 24 * time.Hour, wantCalls: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := base
			calls := 0
			g := &agent.MonitorPathGate{
				Reference: func() bool { calls++; return false },
				Now:       func() time.Time { return now },
			}

			// The first call always primes the cache, and the second one only
			// re-reads once the elapsed time has reached the TTL.
			if g.Blocked() {
				t.Fatal("a clear guard blocked the path on the first call")
			}
			now = now.Add(tc.elapsed)
			if g.Blocked() {
				t.Fatal("a clear guard blocked the path on the second call")
			}
			if calls != tc.wantCalls {
				t.Fatalf("reference calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}

func TestMonitorPathGateRefreshesAtExactTTL(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now := base
	referenceBlocked := false
	calls := 0

	g := &agent.MonitorPathGate{
		Reference: func() bool { calls++; return referenceBlocked },
		Now:       func() time.Time { return now },
	}

	if g.Blocked() {
		t.Fatal("a clear guard blocked the path")
	}
	// The cache is stale exactly at the TTL, so the failure that arrives with
	// the boundary step is read instead of being masked by the cache.
	referenceBlocked = true
	now = now.Add(agent.MonitorPathCacheTTL)
	if !g.Blocked() {
		t.Fatal("a guard failure at the exact cache boundary was not read")
	}
	if calls != 2 {
		t.Fatalf("reference calls = %d, want 2", calls)
	}
}

func TestMonitorPathGateToleratesDefaultClockAndMissingLogger(t *testing.T) {
	t.Parallel()

	// The nil Now fallback uses the real clock; a clear gate must stay clear.
	clear := &agent.MonitorPathGate{
		Resolve:   func() bool { return false },
		Reference: func() bool { return false },
	}
	if clear.Blocked() {
		t.Fatal("a clear gate reported blocked with the default clock")
	}

	// Transitions without a logger must not panic.
	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now := base
	resolveBlocked := false
	silent := &agent.MonitorPathGate{
		Resolve: func() bool { return resolveBlocked },
		Now:     func() time.Time { return now },
	}

	resolveBlocked = true
	if !silent.Blocked() {
		t.Fatal("a failing resolve check did not block")
	}
	resolveBlocked = false
	now = now.Add(time.Second)
	if silent.Blocked() {
		t.Fatal("a recovered gate stayed blocked")
	}
}
