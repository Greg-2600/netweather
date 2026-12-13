package board_test

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestSortedByHostIsASortedCopy(t *testing.T) {
	t.Parallel()

	in := []board.Target{
		{ID: "3", Host: "z.example"},
		{ID: "1", Host: "a.example"},
		{ID: "2", Host: "m.example"},
	}

	got := board.SortedByHost(in)
	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	want := []string{"a.example", "m.example", "z.example"}
	for i, host := range want {
		if got[i].Host != host {
			t.Fatalf("got[%d].Host = %q, want %q", i, got[i].Host, host)
		}
	}

	// Sorting must not reorder the caller's slice or share its backing array.
	if in[0].ID != "3" || in[1].ID != "1" || in[2].ID != "2" {
		t.Fatalf("input was reordered: %+v", in)
	}
	got[0].Name = "mutated"
	for _, target := range in {
		if target.Name == "mutated" {
			t.Fatal("SortedByHost returned the input's backing array")
		}
	}
}

func TestSortedByHostKeepsEqualHostsStable(t *testing.T) {
	t.Parallel()

	// Two probes of one host must not swap places: stable order is what makes
	// the output deterministic when the host key ties.
	in := []board.Target{
		{ID: "second", Host: "same.example"},
		{ID: "first", Host: "same.example"},
	}

	got := board.SortedByHost(in)
	if got[0].ID != "second" || got[1].ID != "first" {
		t.Fatalf("equal hosts were not kept stable: %q, %q", got[0].ID, got[1].ID)
	}
}

func TestSortedByHostHandlesEmptyInput(t *testing.T) {
	t.Parallel()

	if got := board.SortedByHost(nil); len(got) != 0 {
		t.Fatalf("nil input = %d targets, want 0", len(got))
	}
	if got := board.SortedByHost([]board.Target{}); len(got) != 0 {
		t.Fatalf("empty input = %d targets, want 0", len(got))
	}
}
