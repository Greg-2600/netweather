package schedule_test

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/schedule"
)

// A random source is a sampling seam, not a license to leave the documented
// band. These tests pin the fallback used when no source is supplied and the
// clamping that keeps a misbehaving source from subtracting jitter or
// overshooting the fraction.

func draw(v float64) func() float64 { return func() float64 { return v } }

func TestNextUsesHalfJitterWithoutARandomSource(t *testing.T) {
	t.Parallel()

	interval := 120 * time.Second
	got := schedule.Next(interval, 0.20, nil)
	if want := interval + 12*time.Second; got != want {
		t.Fatalf("Next(nil source) = %v, want the deterministic midpoint %v", got, want)
	}
	if again := schedule.Next(interval, 0.20, nil); again != got {
		t.Fatalf("nil source is not deterministic: %v then %v", got, again)
	}
}

func TestNextClampsOutOfRangeRandomDraws(t *testing.T) {
	t.Parallel()

	interval := 120 * time.Second
	const pct = 0.20
	upper := interval + time.Duration(float64(interval)*pct)

	cases := []struct {
		name string
		draw float64
	}{
		{name: "negative", draw: -1},
		{name: "zero", draw: 0},
		{name: "midpoint", draw: 0.5},
		{name: "just below one", draw: 0.999999},
		{name: "one", draw: 1},
		{name: "far above one", draw: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := schedule.Next(interval, pct, draw(tc.draw))
			if got < interval || got > upper {
				t.Fatalf("Next(draw=%v) = %v, outside [%v, %v]", tc.draw, got, interval, upper)
			}
		})
	}

	// A source below zero must not subtract: the floor is literal, and jitter
	// is additive only.
	if got := schedule.Next(interval, pct, draw(-1)); got != interval {
		t.Fatalf("negative draw = %v, want the unjittered interval %v", got, interval)
	}
	// Draws at or above one share the top of the band instead of overshooting.
	if one, over := schedule.Next(interval, pct, draw(1)), schedule.Next(interval, pct, draw(2)); one != over {
		t.Fatalf("draws 1 and 2 differ: %v vs %v", one, over)
	}
	if got := schedule.Next(interval, pct, draw(1)); got <= interval || got >= upper {
		t.Fatalf("draw=1 = %v, want the open upper edge below %v", got, upper)
	}
}

func TestFirstRunClampsRandomDraws(t *testing.T) {
	t.Parallel()

	interval := 120 * time.Second
	top := time.Duration(float64(interval) * 0.95 * 0.999999)

	if got, want := schedule.FirstRun(interval, nil), 57*time.Second; got != want {
		t.Fatalf("FirstRun(nil source) = %v, want the deterministic midpoint %v", got, want)
	}

	cases := []struct {
		name string
		draw float64
		want time.Duration
	}{
		{name: "negative", draw: -1, want: 0},
		{name: "zero", draw: 0, want: 0},
		{name: "one", draw: 1, want: top},
		{name: "above one", draw: 2, want: top},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := schedule.FirstRun(interval, draw(tc.draw))
			if got != tc.want {
				t.Fatalf("FirstRun(draw=%v) = %v, want %v", tc.draw, got, tc.want)
			}
			if got < 0 || got >= interval {
				t.Fatalf("FirstRun(draw=%v) = %v, outside [0, %v)", tc.draw, got, interval)
			}
		})
	}
}
