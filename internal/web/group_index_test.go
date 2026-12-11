package web //nolint:testpackage // the test and benchmark drive the unexported grouping directly

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// TestGroupByPreservesEveryTarget checks the index-based grouping against the
// input: every member appears once, inside the group its key selects, and in
// the severity order the caller supplied.
func TestGroupByPreservesEveryTarget(t *testing.T) {
	targets := atlasBenchTargets(500)

	groups := groupBy(targets, "state")
	seen := 0
	for _, group := range groups {
		if len(group.Targets) != group.Count {
			t.Fatalf("group %q has %d tiles for %d members", group.Name, len(group.Targets), group.Count)
		}
		seen += len(group.Targets)

		want := make([]board.Target, 0, group.Count)
		for _, target := range targets {
			if string(target.State) == group.Name {
				want = append(want, target)
			}
		}
		if len(want) != len(group.Targets) {
			t.Fatalf("group %q has %d tiles, want %d from the input", group.Name, len(group.Targets), len(want))
		}
		for i := range want {
			if got, expected := group.Targets[i].ID, want[i].ID; got != expected {
				t.Fatalf("group %q tile %d = %q, want %q", group.Name, i, got, expected)
			}
		}
	}
	if seen != len(targets) {
		t.Fatalf("grouped %d targets, want %d", seen, len(targets))
	}
}

// TestGroupByLongestDownUsesIndexedMembers pins the header age after the
// grouping changed from copied target slices to indexes into the snapshot.
func TestGroupByLongestDownUsesIndexedMembers(t *testing.T) {
	now := time.Now().UTC()
	targets := []board.Target{
		{ID: "new", Sector: "one", State: board.StateDown, Since: now.Add(-2 * time.Minute)},
		{ID: "old", Sector: "one", State: board.StateDown, Since: now.Add(-3 * time.Hour)},
		{ID: "up", Sector: "one", State: board.StateUp, Since: now.Add(-8 * time.Hour)},
	}

	groups := groupBy(targets, "sector")
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	if !groups[0].LongestDown.Show || !groups[0].LongestDown.Known {
		t.Fatalf("longest down = %+v, want a known age", groups[0].LongestDown)
	}
	if groups[0].LongestDown.Ago != "3h 0m" {
		t.Fatalf("longest down = %q, want %q", groups[0].LongestDown.Ago, "3h 0m")
	}
}

// TestBoardGroupByAllocationBudget guards the copy regression. Grouping a
// thousand targets into twelve sectors cost about 3.0 MB/op while every member
// was copied as a board.Target; indexes brought that to about 1.1 MB/op. The
// tile view then still carried certificate, DNS, ASN and probe fields that no
// template read, so removing them takes grouping to about 0.75 MB/op. The
// budget leaves room for Go runtime changes but rejects either regression.
func TestBoardGroupByAllocationBudget(t *testing.T) {
	targets := atlasBenchTargets(1000)
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			groups := groupBy(targets, "sector")
			if len(groups) != 12 {
				b.Fatalf("groups = %d, want 12", len(groups))
			}
		}
	})
	const budget = 1 << 20
	if got := result.AllocedBytesPerOp(); got > budget {
		t.Fatalf("groupBy allocated %d B/op for 1000 targets, want at most %d", got, budget)
	}
}

// BenchmarkBoardGroupBy isolates the change: grouping a thousand targets must
// not copy the large board.Target drawer struct once per member.
func BenchmarkBoardGroupBy(b *testing.B) {
	targets := atlasBenchTargets(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		groups := groupBy(targets, "sector")
		if len(groups) != 12 {
			b.Fatalf("groups = %d, want 12", len(groups))
		}
	}
}
