package bytecap_test

import (
	"context"
	"math"
	"net"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/bytecap"
)

func fixedClock(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

func TestBudgetAccumulatesAndExhausts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	budget := bytecap.New(100)
	budget.Now = fixedClock(now)

	if budget.Exhausted() {
		t.Fatal("a fresh budget reported exhausted")
	}
	budget.Add(60)
	if budget.Exhausted() {
		t.Fatal("60 of 100 reported exhausted")
	}
	if got := budget.Used(); got != 60 {
		t.Fatalf("used = %d, want 60", got)
	}

	// Reaching the limit is enough: the next probe must not start.
	budget.Add(40)
	if !budget.Exhausted() {
		t.Fatal("a spent budget reported available")
	}
}

func TestBudgetResetsOnANewUTCDay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 23, 59, 0, 0, time.UTC)
	budget := bytecap.New(10)
	budget.Now = func() time.Time { return now }

	budget.Add(10)
	if !budget.Exhausted() {
		t.Fatal("budget not exhausted")
	}

	// A minute later is a new UTC day, so the allowance is fresh.
	now = now.Add(2 * time.Minute)
	if budget.Exhausted() {
		t.Fatal("the new day did not reset the budget")
	}
	if got := budget.Used(); got != 0 {
		t.Fatalf("used after rollover = %d, want 0", got)
	}
}

func TestBudgetAnnouncesOncePerDay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	budget := bytecap.New(5)
	budget.Now = func() time.Time { return now }

	announcements := 0
	budget.OnExhausted = func(used int64) {
		announcements++
		if used != 5 {
			t.Errorf("announced used = %d, want 5", used)
		}
	}

	budget.Add(5)
	for i := 0; i < 5; i++ {
		if !budget.Exhausted() {
			t.Fatal("budget not exhausted")
		}
	}
	if announcements != 1 {
		t.Fatalf("announcements = %d, want exactly one per day", announcements)
	}

	now = now.Add(24 * time.Hour)
	if budget.Exhausted() {
		t.Fatal("the next day started exhausted")
	}
	budget.Add(5)
	if !budget.Exhausted() {
		t.Fatal("budget not exhausted on the second day")
	}
	if announcements != 2 {
		t.Fatalf("announcements = %d, want one for each day", announcements)
	}
}

func TestBudgetCanBeDisabled(t *testing.T) {
	t.Parallel()

	for _, limit := range []int64{0, -1} {
		budget := bytecap.New(limit)
		budget.Add(1 << 30)
		if budget.Exhausted() {
			t.Errorf("limit %d capped the budget", limit)
		}
		if wait := budget.Pace(); wait != 0 {
			t.Errorf("limit %d paced by %v", limit, wait)
		}
	}
}

func TestBudgetAllowanceReportsTheLimit(t *testing.T) {
	t.Parallel()

	for _, limit := range []int64{-1, 0, 1, bytecap.DefaultDailyLimit} {
		budget := bytecap.New(limit)
		if got := budget.Allowance(); got != limit {
			t.Errorf("Allowance() = %d, want %d", got, limit)
		}
	}
}

func TestBudgetIgnoresNonPositiveWrites(t *testing.T) {
	t.Parallel()

	for _, n := range []int64{0, -1, math.MinInt64} {
		budget := bytecap.New(1)
		budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))

		budget.Add(n)
		if got := budget.Used(); got != 0 {
			t.Errorf("Add(%d) recorded %d bytes, want zero", n, got)
		}
		if budget.Exhausted() {
			t.Errorf("Add(%d) exhausted the budget", n)
		}
	}
}

func TestBudgetPaceTruncatesSubNanosecondWaits(t *testing.T) {
	t.Parallel()

	// An enormous allowance makes the even-spend line move faster than a
	// nanosecond per byte. The computed wait rounds down to zero rather than
	// producing a tiny negative duration.
	budget := bytecap.New(math.MaxInt64)
	budget.Now = fixedClock(time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC))

	budget.Add(1)
	if got := budget.Used(); got != 1 {
		t.Fatalf("used = %d, want 1", got)
	}
	if wait := budget.Pace(); wait != 0 {
		t.Fatalf("sub-nanosecond wait = %v, want zero", wait)
	}
}

func TestBudgetPaceSpreadsUsageAcrossTheDay(t *testing.T) {
	t.Parallel()

	dayStart := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	now := dayStart
	budget := bytecap.New(86400) // 1 byte per second for one day
	budget.Now = func() time.Time { return now }

	// A fresh budget has nothing to wait for.
	if wait := budget.Pace(); wait != 0 {
		t.Fatalf("fresh budget paced by %v", wait)
	}

	// One early byte buys about a second of delay: the point is to spend the
	// allowance steadily, not to let the first hour take the whole day.
	budget.Add(1)
	if wait := budget.Pace(); wait <= 0 || wait > 2*time.Second {
		t.Fatalf("one early byte paced by %v, want about one second", wait)
	}

	// At 01:00 the line has earned 3,600 bytes. Spending less than that is
	// still behind schedule, so no delay.
	now = dayStart.Add(time.Hour)
	budget.Add(3000)
	if wait := budget.Pace(); wait != 0 {
		t.Fatalf("usage behind the line paced by %v", wait)
	}

	// Spending the rest of an hour's allowance on top puts usage about an hour
	// ahead of the line, so wait about an hour for the line to catch up.
	budget.Add(4200)
	if wait := budget.Pace(); wait < 55*time.Minute || wait > 65*time.Minute {
		t.Fatalf("an hour ahead paced by %v, want about one hour", wait)
	}
}

func TestBudgetPaceWaitsForMidnightAtTheHardLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 23, 0, 0, 0, time.UTC)
	budget := bytecap.New(10)
	budget.Now = func() time.Time { return now }

	budget.Add(10)
	if !budget.Exhausted() {
		t.Fatal("budget not exhausted")
	}
	if wait := budget.Pace(); wait != time.Hour {
		t.Fatalf("spent budget paced by %v, want one hour until midnight", wait)
	}

	now = now.Add(time.Hour)
	if wait := budget.Pace(); wait != 0 {
		t.Fatalf("new day paced by %v", wait)
	}
}

type fakeConn struct {
	net.Conn
	reads  int
	writes int
}

func (f *fakeConn) Read(p []byte) (int, error) {
	n := copy(p, "abcdef")
	f.reads++
	return n, nil
}

func (f *fakeConn) Write(p []byte) (int, error) {
	f.writes++
	return len(p), nil
}

func TestWrapCountsBothDirections(t *testing.T) {
	t.Parallel()

	budget := bytecap.New(1 << 20)
	conn := &fakeConn{}
	dial := budget.Wrap(func(context.Context, string, string) (net.Conn, error) {
		return conn, nil
	})

	wrapped, err := dial(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrapped.Write([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	if _, err := wrapped.Read(buf); err != nil {
		t.Fatal(err)
	}

	if got, want := budget.Used(), int64(10+6); got != want {
		t.Fatalf("used = %d, want %d", got, want)
	}
	if conn.writes != 1 || conn.reads != 1 {
		t.Fatalf("underlying conn calls = %d writes, %d reads", conn.writes, conn.reads)
	}

	// A dial failure passes through without counting anything.
	failing := budget.Wrap(func(context.Context, string, string) (net.Conn, error) {
		return nil, context.DeadlineExceeded
	})
	if _, err := failing(context.Background(), "tcp", "x"); err == nil {
		t.Fatal("dial failure was swallowed")
	}

	if bytecap.New(1).Wrap(nil) != nil {
		t.Fatal("a nil dial should stay nil")
	}
}
