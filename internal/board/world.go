package board

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Greg-2600/netweather/internal/store"
)

// WorldStates is the per-state count order shared by the world view, its CSV
// export, and the world JSON API.
var WorldStates = []State{
	StateDown, StateDegraded, StateBlocked, StateUnknown, StateConfigError,
	StateUnmeasurable, StateUpReachability, StateUp,
}

// CountrySummary is one country row of the world view. The page, world.csv,
// and GET /api/v1/world all read these rows so ordering, counts, and evidence
// cannot drift between them.
type CountrySummary struct {
	Code         string
	Count        int
	Worst        State
	Counts       map[State]int
	Healthy      bool
	Feed         string
	FeedSeverity string
	FeedLevel    string
	FeedLevelSrc string
	FeedLevelRaw string
}

// SummarizeCountries groups the board by learned country code in worst-first
// order, then code. A target with no learned country is not folded into a real
// code. Feed and bounded level evidence are optional and attach only to the
// country they name.
func SummarizeCountries(targets []Target, overlay map[string]store.ExternalEvent, levels map[string]store.CountryLevel) []CountrySummary {
	byCountry := make(map[string][]int)
	for i, t := range targets {
		code := strings.ToUpper(strings.TrimSpace(t.Country))
		if code == "" {
			continue
		}
		byCountry[code] = append(byCountry[code], i)
	}

	rows := make([]CountrySummary, 0, len(byCountry))
	for code, members := range byCountry {
		counts := make(map[State]int)
		worst := StateUp
		healthy := true
		for _, i := range members {
			t := targets[i]
			counts[t.State]++
			if SeverityRank(t.State) < SeverityRank(worst) {
				worst = t.State
			}
			if t.State != StateUp && t.State != StateUpReachability {
				healthy = false
			}
		}
		row := CountrySummary{
			Code:    code,
			Count:   len(members),
			Worst:   worst,
			Counts:  counts,
			Healthy: healthy,
		}
		if event, ok := overlay[code]; ok {
			row.Feed = event.Feed + " " + event.Kind
			row.FeedSeverity = fmt.Sprintf("%.2f", event.Severity)
		}
		if level, ok := levels[code]; ok {
			row.FeedLevel = fmt.Sprintf("%.2f", level.Level)
			row.FeedLevelSrc = level.Source
			row.FeedLevelRaw = FormatCountryScore(level.Score)
		}
		rows = append(rows, row)
	}

	sort.SliceStable(rows, func(i, j int) bool {
		ri, rj := SeverityRank(rows[i].Worst), SeverityRank(rows[j].Worst)
		if ri != rj {
			return ri < rj
		}
		return rows[i].Code < rows[j].Code
	})
	return rows
}

// FormatCountryScore keeps IODA's unbounded magnitude legible on a small tile.
// The raw value is not a percentage, so it is shown with a magnitude suffix
// beside the normalised relative level rather than as a fake 0-1 fraction.
func FormatCountryScore(v float64) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.1fB", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}
