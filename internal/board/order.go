package board

import (
	"cmp"
	"slices"
)

// SeverityRank orders states by how much attention they need. Lower is worse:
// the grid exists to answer "what is down?", so failures come first.
func SeverityRank(s State) int {
	switch s {
	case StateDown:
		return 0
	case StateDegraded:
		return 1
	case StateBlocked:
		return 2
	case StateUnknown:
		return 3
	case StateConfigError:
		return 4
	case StateUnmeasurable:
		return 5
	case StateUpReachability:
		return 6
	case StateUp:
		return 7
	default:
		return 8
	}
}

// Order returns a copy sorted by severity, then name, then host. The input is
// never mutated: the API keeps source order, while the UI clusters by
// availability.
func Order(targets []Target) []Target {
	out := slices.Clone(targets)
	slices.SortStableFunc(out, compareTargets)
	return out
}

// OrderIndexes sorts indexes into targets by the same severity, name and host
// rule as Order. Only the small int slice moves, so a caller that already owns
// a shared fleet can order a view without copying every target. The targets
// slice is never mutated.
func OrderIndexes(targets []Target, indexes []int) {
	slices.SortStableFunc(indexes, func(i, j int) int {
		return compareTargets(targets[i], targets[j])
	})
}

func compareTargets(a, b Target) int {
	if c := cmp.Compare(SeverityRank(a.State), SeverityRank(b.State)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	return cmp.Compare(a.Host, b.Host)
}
