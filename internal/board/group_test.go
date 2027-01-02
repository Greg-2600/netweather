package board_test

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestGroupMembersSelectsJudgedMembersOnly(t *testing.T) {
	t.Parallel()

	targets := []board.Target{
		{ID: "1", Sector: "financial/banking", Country: "US", State: board.StateUp},
		{ID: "2", Sector: "financial/banking", Country: "us", State: board.StateDown},
		{ID: "3", Sector: "financial/banking", Country: "US", State: board.StateDown, Measurability: "unmeasurable"},
		{ID: "4", Sector: "financial/banking", Country: "US", State: board.StateUnmeasurable},
		{ID: "5", Sector: "airline", Country: "DE", State: board.StateUp},
		{ID: "6", Sector: "", Country: "", State: board.StateUp},
	}

	sector := board.GroupMembers(targets, board.GroupSector, "financial/banking")
	if len(sector) != 2 || sector[0].ID != "1" || sector[1].ID != "2" {
		t.Fatalf("sector members = %+v, want targets 1 and 2", sector)
	}

	country := board.GroupMembers(targets, board.GroupCountry, "Us")
	if len(country) != 2 || country[0].ID != "1" || country[1].ID != "2" {
		t.Fatalf("country members = %+v, want targets 1 and 2", country)
	}

	for _, tc := range []struct {
		name, kind, id string
	}{
		{"empty sector", board.GroupSector, ""},
		{"empty country", board.GroupCountry, ""},
		{"synthetic other", board.GroupSector, "other"},
		{"synthetic none", board.GroupCountry, "none"},
		{"unknown kind", "region", "US"},
	} {
		if got := board.GroupMembers(targets, tc.kind, tc.id); len(got) != 0 {
			t.Errorf("%s returned %+v, want no members", tc.name, got)
		}
	}
}

func TestGroupMembersBoundariesAndOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		targets []board.Target
		kind    string
		id      string
		wantIDs []string
	}{
		{
			name: "empty input",
			kind: board.GroupSector,
			id:   "empty",
		},
		{
			name: "single member",
			targets: []board.Target{
				{ID: "only", Sector: "solo"},
			},
			kind:    board.GroupSector,
			id:      "solo",
			wantIDs: []string{"only"},
		},
		{
			name: "many members preserve input order and unusual key",
			targets: []board.Target{
				{ID: "first", Sector: "banking/credit+union (北)"},
				{ID: "other", Sector: "banking"},
				{ID: "second", Sector: "banking/credit+union (北)"},
				{ID: "third", Sector: "banking/credit+union (北)"},
			},
			kind:    board.GroupSector,
			id:      "banking/credit+union (北)",
			wantIDs: []string{"first", "second", "third"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := board.GroupMembers(tc.targets, tc.kind, tc.id)
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("got %d members, want %d: %+v", len(got), len(tc.wantIDs), got)
			}
			for i, wantID := range tc.wantIDs {
				if got[i].ID != wantID {
					t.Errorf("member %d ID = %q, want %q", i, got[i].ID, wantID)
				}
			}
		})
	}
}

func TestGroupMembersStatusRollupBoundaries(t *testing.T) {
	t.Parallel()

	targets := []board.Target{
		{ID: "up", Sector: "edge", State: board.StateUp},
		{ID: "down", Sector: "edge", State: board.StateDown},
		{ID: "degraded", Sector: "edge", State: board.StateDegraded},
		{ID: "blocked", Sector: "edge", State: board.StateBlocked},
		{ID: "unknown", Sector: "edge", State: board.StateUnknown},
		{ID: "unmeasurable-state", Sector: "edge", State: board.StateUnmeasurable},
		{ID: "unmeasurable-flag", Sector: "edge", State: board.StateUp, Measurability: "unmeasurable"},
	}

	members := board.GroupMembers(targets, board.GroupSector, "edge")
	counts := make(map[board.State]int)
	for _, member := range members {
		counts[member.State]++
	}

	want := map[board.State]int{
		board.StateUp:       1,
		board.StateDown:     1,
		board.StateDegraded: 1,
		board.StateBlocked:  1,
		board.StateUnknown:  1,
	}
	if len(members) != len(want) {
		t.Fatalf("got %d judged members, want %d: %+v", len(members), len(want), members)
	}
	for state, wantCount := range want {
		if counts[state] != wantCount {
			t.Errorf("count for %q = %d, want %d", state, counts[state], wantCount)
		}
	}

	// An empty/synthetic group is the lower boundary: it contributes no
	// members to any aggregate, regardless of the board contents.
	if got := board.GroupMembers(targets, board.GroupSector, ""); len(got) != 0 {
		t.Errorf("empty group returned %+v, want no members", got)
	}
}
