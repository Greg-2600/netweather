package bytecap_test

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/bytecap"
)

// shortConn hands back a fixed payload and an error on every read and write,
// with fewer bytes than the caller asked for.
type shortConn struct {
	net.Conn
	payload string
	err     error
}

func (s *shortConn) Read(p []byte) (int, error) {
	return copy(p, s.payload), s.err
}

func (s *shortConn) Write(p []byte) (int, error) {
	return len(p) / 2, s.err
}

type streamConn struct {
	net.Conn
	reader io.Reader
}

func (s *streamConn) Read(p []byte) (int, error) {
	return s.reader.Read(p)
}

func TestBudgetOverBudgetCountsPastTheLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	budget := bytecap.New(100)
	budget.Now = fixedClock(now)

	var announced int64
	budget.OnExhausted = func(used int64) { announced = used }

	// One request larger than the whole day: the counter must not clamp,
	// and the announcement must carry the real usage.
	budget.Add(150)
	if got := budget.Used(); got != 150 {
		t.Fatalf("used = %d, want 150", got)
	}
	if !budget.Exhausted() {
		t.Fatal("an over-budget day reported available")
	}
	if announced != 150 {
		t.Fatalf("announced used = %d, want 150", announced)
	}

	// Spending continues to be recorded past the limit, and the hard-limit
	// pace waits out the rest of the UTC day (noon, so twelve hours).
	budget.Add(10)
	if got := budget.Used(); got != 160 {
		t.Fatalf("used after more spending = %d, want 160", got)
	}
	if wait := budget.Pace(); wait != 12*time.Hour {
		t.Fatalf("over-budget pace = %v, want the remaining twelve hours", wait)
	}
}

func TestBudgetDisabledBudgetStillCountsUsed(t *testing.T) {
	t.Parallel()

	// A disabled budget is a backstop that never stops a probe, but the
	// counter still records what moved so operators can see the traffic.
	for _, limit := range []int64{0, -1} {
		budget := bytecap.New(limit)
		budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))

		budget.Add(1234)
		if got := budget.Used(); got != 1234 {
			t.Errorf("limit %d recorded used = %d, want 1234", limit, got)
		}
		if budget.Exhausted() {
			t.Errorf("limit %d reported exhausted", limit)
		}
	}
}

func TestBudgetRolloverDropsPartialUse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 20, 0, 0, 0, time.UTC)
	budget := bytecap.New(10)
	budget.Now = func() time.Time { return now }

	budget.Add(9)
	if budget.Exhausted() {
		t.Fatal("9 of 10 reported exhausted")
	}

	// Five hours later is the next UTC day: yesterday's partial spend is
	// gone and the fresh allowance is intact.
	now = now.Add(5 * time.Hour)
	if got := budget.Used(); got != 0 {
		t.Fatalf("used after rollover = %d, want 0", got)
	}
	budget.Add(5)
	if got := budget.Used(); got != 5 {
		t.Fatalf("used on the new day = %d, want 5", got)
	}
	if budget.Exhausted() {
		t.Fatal("5 of 10 on a fresh day reported exhausted")
	}
}

func TestBudgetPaceAllowsExactlyTheEarnedAllowance(t *testing.T) {
	t.Parallel()

	// 86400 bytes over a day is one byte per second, and six hours in the
	// even-spend line has earned exactly a quarter of the allowance: 21600
	// bytes. Landing exactly on the line must not cost any wait; one byte
	// past it must cost about one second.
	dayStart := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	now := dayStart.Add(6 * time.Hour)
	budget := bytecap.New(86400)
	budget.Now = func() time.Time { return now }

	budget.Add(21600)
	if wait := budget.Pace(); wait != 0 {
		t.Fatalf("spending exactly the earned allowance paced by %v", wait)
	}

	budget.Add(1)
	if wait := budget.Pace(); wait <= 0 || wait > 2*time.Second {
		t.Fatalf("one byte past the line paced by %v, want about one second", wait)
	}
}

func TestBudgetWithoutInjectableClockStillWorks(t *testing.T) {
	t.Parallel()

	// A Budget built without New leaves Now nil; every entry point must fall
	// back to the wall clock instead of panicking.
	budget := &bytecap.Budget{Limit: 5}
	if got := budget.Allowance(); got != 5 {
		t.Fatalf("Allowance() = %d, want 5", got)
	}
	budget.Add(5)
	if got := budget.Used(); got != 5 {
		t.Fatalf("used = %d, want 5", got)
	}
	if !budget.Exhausted() {
		t.Fatal("a spent budget reported available")
	}
	if wait := budget.Pace(); wait < 0 || wait > 24*time.Hour {
		t.Fatalf("spent budget paced by %v, want the rest of the day", wait)
	}
}

func TestBudgetAddIsSafeUnderConcurrentUse(t *testing.T) {
	t.Parallel()

	// Every probe wraps its own connection but shares the day's total, so
	// concurrent Add calls must not lose or double-count bytes.
	budget := bytecap.New(1 << 20)
	budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))

	const writers, perWriter = 8, 1250
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				budget.Add(1)
			}
		}()
	}
	wg.Wait()

	if got, want := budget.Used(), int64(writers*perWriter); got != want {
		t.Fatalf("used = %d, want %d", got, want)
	}
}

func TestWrapDisabledBudgetCountsButNeverExhausts(t *testing.T) {
	t.Parallel()

	budget := bytecap.New(0)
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

	if got := budget.Used(); got != 16 {
		t.Fatalf("used = %d, want 16", got)
	}
	if budget.Exhausted() {
		t.Fatal("a disabled budget reported exhausted")
	}
}

func TestWrapKeepsCountingAfterExhaustion(t *testing.T) {
	t.Parallel()

	// Exhaustion stops the next probe from starting; it does not stop the
	// counter. Reads on connections already open keep landing in the total.
	budget := bytecap.New(5)
	budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))

	conn := &fakeConn{}
	dial := budget.Wrap(func(context.Context, string, string) (net.Conn, error) {
		return conn, nil
	})
	wrapped, err := dial(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	for i := 0; i < 2; i++ {
		if _, err := wrapped.Read(buf); err != nil {
			t.Fatal(err)
		}
	}

	if got := budget.Used(); got != 12 {
		t.Fatalf("used = %d, want 12", got)
	}
	if !budget.Exhausted() {
		t.Fatal("12 of 5 reported available")
	}
}

func TestWrapCountsPartialReadsAndFailedWrites(t *testing.T) {
	t.Parallel()

	// Bytes that moved before an error still crossed the wire and must be
	// counted; an empty read moves nothing and must not be counted.
	budget := bytecap.New(1 << 20)
	budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))

	conn := &shortConn{payload: "abc", err: io.ErrUnexpectedEOF}
	dial := budget.Wrap(func(context.Context, string, string) (net.Conn, error) {
		return conn, nil
	})
	wrapped, err := dial(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}

	n, err := wrapped.Read(make([]byte, 16))
	if n != 3 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read = (%d, %v), want (3, io.ErrUnexpectedEOF)", n, err)
	}
	n, err = wrapped.Write(make([]byte, 10))
	if n != 5 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Write = (%d, %v), want (5, io.ErrUnexpectedEOF)", n, err)
	}
	n, err = wrapped.Read(make([]byte, 0))
	if n != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("empty Read = (%d, %v), want (0, io.ErrUnexpectedEOF)", n, err)
	}

	if got := budget.Used(); got != 8 {
		t.Fatalf("used = %d, want 8", got)
	}
}

func TestWrapCountsBoundaryAndChunkedReads(t *testing.T) {
	t.Parallel()

	const limit = int64(5)
	cases := []struct {
		name          string
		limit         int64
		payload       string
		wantUsed      int64
		wantExhausted bool
		wantReads     int
	}{
		{name: "zero cap is disabled", limit: 0, payload: "abcde", wantUsed: 5, wantReads: 3},
		{name: "negative cap is disabled", limit: -1, payload: "abcde", wantUsed: 5, wantReads: 3},
		{name: "empty reader", limit: limit, wantExhausted: false},
		{name: "exact limit", limit: limit, payload: "abcde", wantUsed: limit, wantExhausted: true, wantReads: 3},
		{name: "one byte over limit", limit: limit, payload: "abcdef", wantUsed: limit + 1, wantExhausted: true, wantReads: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			budget := bytecap.New(tc.limit)
			budget.Now = fixedClock(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))
			conn := &streamConn{reader: strings.NewReader(tc.payload)}
			dial := budget.Wrap(func(context.Context, string, string) (net.Conn, error) {
				return conn, nil
			})
			wrapped, err := dial(context.Background(), "tcp", "example.com:443")
			if err != nil {
				t.Fatal(err)
			}

			var got strings.Builder
			reads := 0
			for {
				buf := make([]byte, 2)
				n, readErr := wrapped.Read(buf)
				if n > 0 {
					reads++
					got.Write(buf[:n])
				}
				if errors.Is(readErr, io.EOF) {
					break
				}
				if readErr != nil {
					t.Fatalf("Read() error = %v, want EOF", readErr)
				}
				if n == 0 {
					t.Fatal("Read() returned no bytes and no error")
				}
			}

			if got.String() != tc.payload {
				t.Fatalf("read payload = %q, want %q", got.String(), tc.payload)
			}
			if reads != tc.wantReads {
				t.Fatalf("positive reads = %d, want %d", reads, tc.wantReads)
			}
			if got := budget.Used(); got != tc.wantUsed {
				t.Fatalf("used = %d, want %d", got, tc.wantUsed)
			}
			if got := budget.Exhausted(); got != tc.wantExhausted {
				t.Fatalf("exhausted = %t, want %t", got, tc.wantExhausted)
			}
		})
	}
}
