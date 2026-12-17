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
