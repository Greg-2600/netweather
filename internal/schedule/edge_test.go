package schedule_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/schedule"
)

// Edge cases the main suite and jitter_bounds_test.go leave open: zero and
// negative intervals, exact boundary times, an overflowing interval, ramp
// shapes the happy path misses, host-key edge forms, and limiter bookkeeping.
// Everything here is offline and deterministic.

func TestNextZeroAndNegativeIntervalsClampBeforeJitter(t *testing.T) {
	t.Parallel()

	// The floor is applied before the jitter spread, so a clamped interval
	// jitters from the floor, not from the raw (smaller) value.
	cases := []struct {
		name     string
		interval time.Duration
	}{
		{name: "zero", interval: 0},
		{name: "negative", interval: -time.Hour},
		{name: "one nanosecond below floor", interval: schedule.Floor - time.Nanosecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := schedule.Next(tc.interval, 0.20, fixed(0.5))
			want := schedule.Floor + time.Duration(float64(schedule.Floor)*0.20*0.5)
			if got != want {
				t.Fatalf("Next(%v, 0.20) = %v, want the floored interval %v", tc.interval, got, want)
			}
		})
	}
}

func TestNextFullJitterFractionAndOverflow(t *testing.T) {
	t.Parallel()

	// pct=0 adds nothing even at the top of the random band.
	if got := schedule.Next(60*time.Second, 0, fixed(1)); got != 60*time.Second {
		t.Fatalf("pct=0 -> %v, want the plain interval", got)
	}

	// pct=1 is allowed: jitter can reach a full interval, never beyond.
	interval := 60 * time.Second
	if got, want := schedule.Next(interval, 1, fixed(0.5)), interval+interval/2; got != want {
		t.Fatalf("pct=1, rnd=0.5 -> %v, want %v", got, want)
	}

	// An absurd interval whose spread would overflow the duration still
	// obeys the guardrail: nothing ever comes back below Floor.
	if got := schedule.Next(time.Duration(math.MaxInt64), 0.20, fixed(0.5)); got != schedule.Floor {
		t.Fatalf("overflowing interval -> %v, want the floor %v", got, schedule.Floor)
	}
}

func TestFirstRunNegativeIntervalUsesFlooredSpread(t *testing.T) {
	t.Parallel()

	got := schedule.FirstRun(-time.Hour, fixed(0.5))
	want := time.Duration(float64(schedule.Floor) * 0.95 * 0.5)
	if got != want {
		t.Fatalf("FirstRun(negative) = %v, want the floored midpoint %v", got, want)
	}
	if got := schedule.FirstRun(-time.Hour, fixed(0)); got != 0 {
		t.Fatalf("FirstRun(negative, rnd=0) = %v, want 0", got)
	}
}

func TestDueBoundaryTimes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		last     time.Duration // offset from now; negative means in the past
		interval time.Duration
		want     bool
	}{
		{name: "just ran", last: 0, interval: time.Minute, want: false},
		{name: "exact boundary", last: -time.Minute, interval: time.Minute, want: true},
		{name: "one nanosecond short of floor", last: -(schedule.Floor - time.Nanosecond), interval: time.Second, want: false},
		{name: "exact floor", last: -schedule.Floor, interval: time.Second, want: true},
		{name: "negative interval clamps to floor, short", last: -(schedule.Floor - time.Nanosecond), interval: -time.Hour, want: false},
		{name: "negative interval clamps to floor, at", last: -schedule.Floor, interval: -time.Hour, want: true},
		{name: "last in the future", last: time.Hour, interval: time.Minute, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := schedule.Due(now, now.Add(tc.last), tc.interval); got != tc.want {
				t.Fatalf("Due(last=now%+v, interval=%v) = %v, want %v", tc.last, tc.interval, got, tc.want)
			}
		})
	}
}

func TestRampRateFlatAndNegativeDuration(t *testing.T) {
	t.Parallel()

	const start, ceiling = 2.0, 20.0
	ten := 10 * time.Minute

	// A negative duration is invalid input: behave like an immediate ceiling.
	if got := schedule.RampRate(time.Second, -time.Minute, start, ceiling); got != ceiling {
		t.Fatalf("negative duration -> %v, want the ceiling", got)
	}

	// start == ceiling: the ramp is flat at that rate for the whole window.
	if got := schedule.RampRate(ten/2, ten, 5, 5); got != 5 {
		t.Fatalf("flat ramp midpoint -> %v, want 5", got)
	}

	// One nanosecond before the end the rate is still climbing: strictly
	// inside the band, never at the ceiling early.
	got := schedule.RampRate(ten-time.Nanosecond, ten, start, ceiling)
	if got <= start || got >= ceiling {
		t.Fatalf("elapsed one ns before the end -> %v, want strictly inside (%v, %v)", got, start, ceiling)
	}
}

func TestHostKeyEdgeForms(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"  example.com  ": "example.com",
		"   ":             "",
		"EXAMPLE.COM":     "example.com",
		"co.uk":           "co.uk",
		"::1":             "::1",
		"[::1]:443":       "::1",
	}

	for in, want := range tests {
		if got := schedule.HostKey(in); got != want {
			t.Errorf("HostKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLimiterInFlightAccounting(t *testing.T) {
	t.Parallel()

	l := schedule.NewLimiter()
	if l.InFlight() != 0 {
		t.Fatalf("fresh limiter reports %d in flight", l.InFlight())
	}

	relA, ok := l.TryAcquire("alpha.example")
	if !ok {
		t.Fatal("first acquire failed")
	}
	relB, ok := l.TryAcquire("beta.example")
	if !ok {
		t.Fatal("second host acquire failed")
	}
	if l.InFlight() != 2 {
		t.Fatalf("two hosts in flight = %d, want 2", l.InFlight())
	}

	// Case and a trailing dot name the same registrable domain, so they must
	// contend on one slot.
	if _, ok := l.TryAcquire("ALPHA.example."); ok {
		t.Fatal("case and trailing dot must share the slot")
	}

	relA()
	if l.InFlight() != 1 {
		t.Fatalf("after one release in flight = %d, want 1", l.InFlight())
	}
	relB()
	if l.InFlight() != 0 {
		t.Fatalf("after full release in flight = %d, want 0", l.InFlight())
	}
}

func TestLimiterAcquireDeadlineWhileSlotHeld(t *testing.T) {
	t.Parallel()

	l := schedule.NewLimiter()
	release, err := l.Acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(ctx, "example.com"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire on a held slot -> %v, want DeadlineExceeded", err)
	}

	// A different host is unaffected by the held slot.
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	release2, err := l.Acquire(ctx2, "other.example")
	if err != nil {
		t.Fatalf("acquire on a free host: %v", err)
	}
	release2()
}
