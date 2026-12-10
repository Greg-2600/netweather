package tracebudget_test

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/tracebudget"
)

func TestGovernorAllowsTheLimitPerWindow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(2, time.Hour)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}
	if ok, _ := g.Allow(); !ok {
		t.Fatal("the second run was refused")
	}

	ok, retry := g.Allow()
	if ok {
		t.Fatal("a third run was allowed")
	}
	if retry <= 0 || retry > time.Hour {
		t.Fatalf("retry = %v, want a positive time inside the window", retry)
	}

	// The next window starts a fresh count.
	now = now.Add(time.Hour + time.Second)
	if ok, _ := g.Allow(); !ok {
		t.Fatal("a new window refused its first run")
	}
}

func TestGovernorReportsConfiguredBudget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		limit  int
		window time.Duration
		want   time.Duration
	}{
		{name: "explicit window", limit: 3, window: 2 * time.Hour, want: 2 * time.Hour},
		{name: "zero window defaults to an hour", limit: 3, window: 0, want: time.Hour},
		{name: "negative window defaults to an hour", limit: 3, window: -time.Minute, want: time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := tracebudget.New(tt.limit, tt.window)
			if got := g.Limit(); got != tt.limit {
				t.Fatalf("Limit() = %d, want %d", got, tt.limit)
			}
			if got := g.Window(); got != tt.want {
				t.Fatalf("Window() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGovernorRetryHintCountsDown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(1, time.Hour)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}
	if ok, retry := g.Allow(); ok || retry != time.Hour {
		t.Fatalf("Allow() = %v, %v; want false, %v at the start of the window", ok, retry, time.Hour)
	}

	now = now.Add(20 * time.Minute)
	if ok, retry := g.Allow(); ok || retry != 40*time.Minute {
		t.Fatalf("Allow() = %v, %v; want false, %v after 20 minutes", ok, retry, 40*time.Minute)
	}
}

func TestGovernorFailsClosed(t *testing.T) {
	t.Parallel()

	// A zero or negative limit is a deliberate "no traces" configuration, not
	// unlimited.
	for _, limit := range []int{0, -1} {
		g := tracebudget.New(limit, time.Hour)
		if ok, _ := g.Allow(); ok {
			t.Fatalf("a limit of %d allowed a run", limit)
		}
	}
}

func TestGovernorResetsAtTheWindowBoundary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(1, time.Hour)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}
	now = now.Add(time.Hour - time.Nanosecond)
	if ok, _ := g.Allow(); ok {
		t.Fatal("a run was allowed before the window elapsed")
	}
	now = now.Add(time.Nanosecond)
	if ok, _ := g.Allow(); !ok {
		t.Fatal("a run was refused at the window boundary")
	}
}

func TestGovernorZeroWindowUsesAnHour(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(1, 0)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}
	if ok, _ := g.Allow(); ok {
		t.Fatal("the second run was allowed in the same hour")
	}
	now = now.Add(time.Hour)
	if ok, _ := g.Allow(); !ok {
		t.Fatal("an hour did not reset the window")
	}
}
