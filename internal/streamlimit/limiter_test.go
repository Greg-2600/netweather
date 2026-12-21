package streamlimit_test

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/streamlimit"
)

func TestAcquireEnforcesPerIPAndTotal(t *testing.T) {
	t.Parallel()

	l := streamlimit.New(2, 1)

	releaseA, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("first slot was refused")
	}
	if _, ok := l.Acquire("10.0.0.1"); ok {
		t.Fatal("a second connection from the same IP was allowed")
	}

	releaseB, ok := l.Acquire("10.0.0.2")
	if !ok {
		t.Fatal("a second IP was refused while below the total")
	}
	if _, ok := l.Acquire("10.0.0.3"); ok {
		t.Fatal("the total cap was not enforced")
	}

	releaseA()
	releaseB()

	total, perIP := l.Counts()
	if total != 0 || len(perIP) != 0 {
		t.Fatalf("counts after release = %d, %+v", total, perIP)
	}
}

func TestReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	l := streamlimit.New(1, 1)
	release, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("slot was refused")
	}

	release()
	release()
	release()

	total, _ := l.Counts()
	if total != 0 {
		t.Fatalf("double release left total = %d", total)
	}

	// A double release must not free someone else's slot either.
	release2, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("slot was not reusable after release")
	}
	defer release2()
}

func TestDefaultsCannotBeDisabled(t *testing.T) {
	t.Parallel()

	l := streamlimit.New(0, -1)

	// The default per-IP cap is 8, so the ninth from one address is refused.
	releases := make([]func(), 0, streamlimit.DefaultPerIP)
	for i := 0; i < streamlimit.DefaultPerIP; i++ {
		release, ok := l.Acquire("10.0.0.1")
		if !ok {
			t.Fatalf("connection %d was refused under the default cap", i+1)
		}
		releases = append(releases, release)
	}
	if _, ok := l.Acquire("10.0.0.1"); ok {
		t.Fatal("the default per-IP cap was not enforced")
	}
	for _, release := range releases {
		release()
	}

	// Another IP is still served, proving the total default is not exhausted.
	release, ok := l.Acquire("10.0.0.2")
	if !ok {
		t.Fatal("a different IP was refused")
	}
	release()
}

func TestZeroAndNegativeLimitsFallBackToDefaults(t *testing.T) {
	t.Parallel()

	// Test various combinations of <= 0 inputs to New.
	for _, tc := range []struct {
		name     string
		maxTotal int
		maxPerIP int
	}{
		{"zero total and negative perIP", 0, -5},
		{"negative total and zero perIP", -10, 0},
		{"both zero", 0, 0},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := streamlimit.New(tc.maxTotal, tc.maxPerIP)
			// Verify defaults are active by acquiring up to DefaultPerIP for one IP.
			var releases []func()
			for i := 0; i < streamlimit.DefaultPerIP; i++ {
				rel, ok := l.Acquire("192.168.1.1")
				if !ok {
					t.Fatalf("failed to acquire stream %d under fallback defaults", i+1)
				}
				releases = append(releases, rel)
			}
			// Next one from same IP should fail perIP limit
			if _, ok := l.Acquire("192.168.1.1"); ok {
				t.Fatal("expected per-IP default limit to be enforced")
			}
			for _, rel := range releases {
				rel()
			}
		})
	}
}

func TestExactBoundaryCountsAndExhaustionAndReset(t *testing.T) {
	t.Parallel()

	// Limiter with maxTotal=3, maxPerIP=2
	l := streamlimit.New(3, 2)

	// IP 1 acquires 2 (reaching maxPerIP)
	rel1A, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("failed 1A")
	}
	rel1B, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("failed 1B")
	}
	if _, ok := l.Acquire("10.0.0.1"); ok {
		t.Fatal("allowed 3rd connection from IP 1 (should hit maxPerIP=2)")
	}

	// IP 2 acquires 1 (total is now 3: two from IP1, one from IP2)
	rel2A, ok := l.Acquire("10.0.0.2")
	if !ok {
		t.Fatal("failed 2A")
	}

	// Total limit should now be exhausted (maxTotal=3)
	if _, ok := l.Acquire("10.0.0.3"); ok {
		t.Fatal("allowed connection when total limit (3) was exhausted")
	}

	// Verify Counts() reports exact counts
	total, perIP := l.Counts()
	if total != 3 {
		t.Fatalf("expected total 3, got %d", total)
	}
	if perIP["10.0.0.1"] != 2 || perIP["10.0.0.2"] != 1 {
		t.Fatalf("unexpected per-IP counts: %+v", perIP)
	}

	// Release one from IP1; total drops to 2, IP1 count drops to 1
	rel1A()

	total, perIP = l.Counts()
	if total != 2 {
		t.Fatalf("expected total 2 after release, got %d", total)
	}
	if perIP["10.0.0.1"] != 1 {
		t.Fatalf("expected IP1 count 1, got %d", perIP["10.0.0.1"])
	}

	// Now a new IP or IP1 can acquire again
	rel1C, ok := l.Acquire("10.0.0.1")
	if !ok {
		t.Fatal("failed to acquire after partial release")
	}

	// Release remaining and verify full reset
	rel1B()
	rel1C()
	rel2A()

	total, perIP = l.Counts()
	if total != 0 || len(perIP) != 0 {
		t.Fatalf("expected complete reset (total=0, len(perIP)=0), got total=%d, perIP=%+v", total, perIP)
	}
}
