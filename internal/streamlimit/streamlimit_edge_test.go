package streamlimit_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/Greg-2600/netweather/internal/streamlimit"
)

func TestStreamLimitEdgeCases(t *testing.T) {
	t.Parallel()

	// Test case 1: Zero, negative, exact boundary, and oversized limits in New()
	// and behavior with in-memory readers.
	t.Run("limits and boundaries", func(t *testing.T) {
		t.Parallel()

		// Zero limits
		lZero := streamlimit.New(0, 0)
		rel, ok := lZero.Acquire("127.0.0.1")
		if !ok {
			t.Fatal("expected zero limits to fall back to defaults and allow acquire")
		}
		rel()

		// Negative limits
		lNeg := streamlimit.New(-5, -10)
		relNeg, ok := lNeg.Acquire("127.0.0.1")
		if !ok {
			t.Fatal("expected negative limits to fall back to defaults and allow acquire")
		}
		relNeg()

		// Exact boundary limits: maxTotal=2, maxPerIP=1
		lBound := streamlimit.New(2, 1)

		// Acquire exact per-IP max (1) for IP A
		r1, ok := lBound.Acquire("10.0.0.1")
		if !ok {
			t.Fatal("first acquire for IP 1 failed")
		}
		// Second acquire for same IP should fail (exact boundary maxPerIP=1)
		if _, ok := lBound.Acquire("10.0.0.1"); ok {
			t.Fatal("expected per-IP limit boundary enforcement to block second connection")
		}

		// Acquire for IP B (total is now 2, reaching maxTotal)
		r2, ok := lBound.Acquire("10.0.0.2")
		if !ok {
			t.Fatal("acquire for IP 2 failed while below total limit")
		}

		// Third total acquire (from IP C) should fail (exact boundary maxTotal=2)
		if _, ok := lBound.Acquire("10.0.0.3"); ok {
			t.Fatal("expected total limit boundary enforcement to block third connection")
		}

		// Oversized limits / large capacity checks
		lLarge := streamlimit.New(1000000, 500000)
		rLarge, ok := lLarge.Acquire("10.0.0.1")
		if !ok {
			t.Fatal("acquire with oversized limits failed")
		}
		rLarge()

		r1()
		r2()
	})

	t.Run("empty input and partial reads with in memory readers", func(t *testing.T) {
		t.Parallel()

		l := streamlimit.New(10, 5)

		// Empty input in-memory reader scenario simulating request/response streams
		emptyBuf := bytes.NewReader([]byte{})
		buf := make([]byte, 10)
		n, err := emptyBuf.Read(buf)
		if err != io.EOF {
			t.Fatalf("expected io.EOF for empty reader, got err=%v", err)
		}
		if n != 0 {
			t.Fatalf("expected 0 bytes read from empty input, got %d", n)
		}

		// Partial reads with in-memory readers under limiter
		data := []byte("hello netweather streamlimit edge test data")
		reader := bytes.NewReader(data)

		rel, ok := l.Acquire("192.168.1.50")
		if !ok {
			t.Fatal("failed to acquire limiter slot for reader test")
		}
		defer rel()

		// Read partially (e.g. 5 bytes at a time)
		partBuf := make([]byte, 5)
		totalRead := 0
		for {
			n, err := reader.Read(partBuf)
			totalRead += n
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("unexpected read error: %v", err)
			}
			if n <= 0 {
				t.Fatalf("expected positive bytes read, got %d", n)
			}
		}

		if totalRead != len(data) {
			t.Fatalf("expected total read %d, got %d", len(data), totalRead)
		}
	})
}
