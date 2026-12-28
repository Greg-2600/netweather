package tracebudget_test

import (
	"sync"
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

func TestGovernorZeroOrNegativeLimitRetriesTheFullWindow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for _, limit := range []int{0, -1, -100} {
		g := tracebudget.New(limit, 2*time.Hour)
		g.SetClock(func() time.Time { return now })

		// A non-positive limit spends nothing, so the retry hint is the whole
		// window every time; it must not count down as if a run were spent.
		for i := range 3 {
			ok, retry := g.Allow()
			if ok {
				t.Fatalf("limit %d allowed run %d", limit, i+1)
			}
			if retry != 2*time.Hour {
				t.Fatalf("limit %d run %d: retry = %v, want the full %v", limit, i+1, retry, 2*time.Hour)
			}
		}
	}
}

func TestGovernorNegativeWindowBehavesLikeAnHour(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(1, -time.Minute)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}
	ok, retry := g.Allow()
	if ok || retry != time.Hour {
		t.Fatalf("Allow() = %v, %v; want false, %v at the start of the window", ok, retry, time.Hour)
	}

	now = now.Add(time.Hour)
	if ok, _ := g.Allow(); !ok {
		t.Fatal("an hour did not reset the window")
	}
}

func TestGovernorRetryHintReachesOneNanosecondBeforeReset(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	now := start
	g := tracebudget.New(1, time.Hour)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}

	now = start.Add(time.Hour - time.Nanosecond)
	if ok, retry := g.Allow(); ok || retry != time.Nanosecond {
		t.Fatalf("Allow() = %v, %v; want false, %v one nanosecond before reset", ok, retry, time.Nanosecond)
	}
}

func TestGovernorCountersResetEveryWindow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(2, time.Hour)
	g.SetClock(func() time.Time { return now })

	// Three consecutive windows, each spending its full budget then being
	// refused, must behave identically to the first one.
	for window := range 3 {
		if ok, _ := g.Allow(); !ok {
			t.Fatalf("window %d refused its first run", window+1)
		}
		if ok, _ := g.Allow(); !ok {
			t.Fatalf("window %d refused its second run", window+1)
		}
		if ok, _ := g.Allow(); ok {
			t.Fatalf("window %d allowed a third run", window+1)
		}
		now = now.Add(time.Hour)
	}
}

func TestGovernorRetryAfterResetIsMeasuredFromTheNewWindow(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	now := start
	g := tracebudget.New(1, time.Hour)
	g.SetClock(func() time.Time { return now })

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}

	// Spend one run in the second window partway through, then exhaust it
	// again: the hint must count down from the second window's start, not
	// from the first.
	now = start.Add(90 * time.Minute)
	if ok, _ := g.Allow(); !ok {
		t.Fatal("the second window refused its first run")
	}
	now = start.Add(100 * time.Minute)
	ok, retry := g.Allow()
	if ok || retry != 50*time.Minute {
		t.Fatalf("Allow() = %v, %v; want false, %v counted from the second window's start", ok, retry, 50*time.Minute)
	}
}

func TestGovernorSetClockTakesEffectAfterUse(t *testing.T) {
	t.Parallel()

	g := tracebudget.New(1, time.Hour)
	realNow := time.Now()

	if ok, _ := g.Allow(); !ok {
		t.Fatal("the first run was refused")
	}

	// Replacing the clock with a frozen time past the window must reset the
	// count even though Allow already ran on the real clock.
	g.SetClock(func() time.Time { return realNow.Add(2 * time.Hour) })
	if ok, _ := g.Allow(); !ok {
		t.Fatal("the new window refused its first run")
	}
	if ok, _ := g.Allow(); ok {
		t.Fatal("the new window allowed a second run")
	}
}

func TestGovernorConcurrentAllowsSpendExactlyTheLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	g := tracebudget.New(5, time.Hour)
	g.SetClock(func() time.Time { return now })

	const callers = 50
	var mu sync.Mutex
	granted := 0

	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := g.Allow(); ok {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if granted != 5 {
		t.Fatalf("granted = %d, want exactly the limit of 5", granted)
	}
	if ok, _ := g.Allow(); ok {
		t.Fatal("a run was allowed after concurrent callers spent the budget")
	}
}
