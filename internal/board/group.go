package board

import "strings"

// The grouping kinds shared by the board's daily history strip and the API.
const (
	GroupSector  = "sector"
	GroupCountry = "country"
)

// GroupMembers returns the targets counted in one real sector or country
// group. Unmeasurable targets stay in the board's quiet bucket rather than
// their old sector or country group, so they are excluded here too. Country
// matching is case-insensitive because a reader may type the code in upper
// case. The synthetic blank sector, "other", and unknown-country buckets are
// not real groups and return no members.
func GroupMembers(targets []Target, kind, id string) []Target {
	if id == "" {
		return nil
	}
	out := make([]Target, 0, len(targets))
	for _, t := range targets {
		if t.State == StateUnmeasurable || t.Measurability == "unmeasurable" {
			continue
		}
		switch kind {
		case GroupSector:
			if t.Sector != id {
				continue
			}
		case GroupCountry:
			if !strings.EqualFold(t.Country, id) {
				continue
			}
		default:
			return nil
		}
		out = append(out, t)
	}
	return out
}
