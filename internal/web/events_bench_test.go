package web //nolint:testpackage // the test and benchmark drive the unexported delta helper directly

import (
	"fmt"
	"sort"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

// TestChangedStateIDs pins what a live delta contains: a target whose state
// moved, plus one the previous snapshot did not have. An unchanged target is
// not repeated, and a target that left the fleet is not revived.
func TestChangedStateIDs(t *testing.T) {
	prev := map[string]board.StateTarget{
		"unchanged": {ID: "unchanged", State: board.StateUp},
		"moved":     {ID: "moved", State: board.StateUp},
		"removed":   {ID: "removed", State: board.StateDown},
	}
	current := map[string]board.StateTarget{
		"unchanged": {ID: "unchanged", State: board.StateUp},
		"moved":     {ID: "moved", State: board.StateDown},
		"new":       {ID: "new", State: board.StateUnknown},
	}

	got := changedStateIDs(nil, prev, current)
	want := []string{"moved", "new"}
	if len(got) != len(want) {
		t.Fatalf("changed ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("changed ids = %v, want %v", got, want)
		}
	}

	// A reused buffer must not leak IDs from the previous delta.
	if again := changedStateIDs(got[:0], current, current); len(again) != 0 {
		t.Fatalf("unchanged snapshot reported %v, want no ids", again)
	}
}

// TestStateDeltaIDsDoNotScaleWithFleet guards the regression: the old delta
// shape allocated one ID per target (about 32 KB at the 2000-target cap) on
// every agent batch. Scanning and sorting only the changed IDs must stay far
// below that even when the fleet grows.
func TestStateDeltaIDsDoNotScaleWithFleet(t *testing.T) {
	prev, current := stateDeltaBenchMaps(2000)
	result := testing.Benchmark(func(b *testing.B) {
		dst := make([]string, 0, 16)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			dst = changedStateIDs(dst[:0], prev, current)
			if len(dst) != 1 {
				b.Fatalf("changed = %d, want 1", len(dst))
			}
		}
	})
	if got := result.AllocedBytesPerOp(); got > 1<<10 {
		t.Fatalf("changedStateIDs allocated %d B/op, want at most %d", got, 1<<10)
	}
}

func stateDeltaBenchMaps(fleet int) (prev, current map[string]board.StateTarget) {
	prev = make(map[string]board.StateTarget, fleet)
	current = make(map[string]board.StateTarget, fleet)
	for i := 0; i < fleet; i++ {
		id := fmt.Sprintf("target-%04d", i)
		row := board.StateTarget{ID: id, Host: id + ".example.com", Name: id, State: board.StateUp}
		prev[id] = row
		current[id] = row
	}
	// One target moves between batches, which is the common live-delta shape.
	current["target-1000"] = board.StateTarget{
		ID: "target-1000", Host: "target-1000.example.com",
		Name: "target-1000", State: board.StateDown,
	}
	return prev, current
}

// BenchmarkStateDeltaIDs compares the old delta shape, which allocated and
// sorted an ID for every target on every agent batch, with sorting only the
// targets whose state moved. The fleet is the shipped 2000-target cap.
func BenchmarkStateDeltaIDs(b *testing.B) {
	const fleet = 2000
	prev, current := stateDeltaBenchMaps(fleet)

	b.Run("sort-all", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ids := make([]string, 0, len(current))
			for id := range current {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			changed := 0
			for _, id := range ids {
				t := current[id]
				if before, seen := prev[id]; seen && before.State == t.State {
					continue
				}
				changed++
			}
			if changed != 1 {
				b.Fatalf("changed = %d, want 1", changed)
			}
		}
	})

	b.Run("changed-only", func(b *testing.B) {
		dst := make([]string, 0, 16)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dst = changedStateIDs(dst[:0], prev, current)
			if len(dst) != 1 {
				b.Fatalf("changed = %d, want 1", len(dst))
			}
		}
	})
}
