package board

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// HubEndpoint is one placed us/hub endpoint in the hub view's display order.
// The JSON and CSV exports both read these rows so the API client, the page,
// and the download cannot disagree about placement or ordering.
type HubEndpoint struct {
	City       string
	State      string
	Site       string
	ID         string
	Host       string
	StateLabel string
	Stage      string
	ErrorClass string
}

// HubCityScore is the state a city marker may claim. A bot challenge, an
// unmeasurable path, and a target that has never been up stay on their own
// tiles: none of them is a city outage, so they do not paint the marker while
// another endpoint can be judged (ROADMAP §7, issue #115).
type HubCityScore struct {
	Worst State
	// Label overrides Worst.Text when the only evidence is a bot challenge.
	// The stored state stays blocked; the city should not read as a bare block.
	Label string
	Note  string
}

// Text returns the city's display label.
func (s HubCityScore) Text() string {
	if s.Label != "" {
		return s.Label
	}
	return s.Worst.Text()
}

// HubPlacement pairs an ordered endpoint row with the target behind it, so a
// renderer can draw the tile without reparsing the name or re-sorting.
type HubPlacement struct {
	Target Target
	Row    HubEndpoint
}

// HubCity is one city block in the hub view. Endpoints are ordered
// worst-first by state severity, then target name.
type HubCity struct {
	City      string
	State     string
	Label     string
	Score     HubCityScore
	Area      int
	Endpoints []HubPlacement
}

// HubResult is the shared hub builder output: the city blocks in display
// order and the count of us/hub targets whose names did not follow the
// convention and were not placed.
type HubResult struct {
	Cities    []HubCity
	Malformed int
}

// Rows flattens the result in display order (city-worst, then endpoint
// severity) for the CSV and JSON exports.
func (r HubResult) Rows() []HubEndpoint {
	total := 0
	for _, city := range r.Cities {
		total += len(city.Endpoints)
	}
	out := make([]HubEndpoint, 0, total)
	for _, city := range r.Cities {
		for _, ep := range city.Endpoints {
			out = append(out, ep.Row)
		}
	}
	return out
}

// ParseHubName reads the "City, ST hub — site" naming convention without a
// schema change. The state must be a two-letter uppercase code, so a malformed
// name is reported rather than silently grouped under a guessed city.
func ParseHubName(name string) (city, state, site string, ok bool) {
	comma := strings.Index(name, ", ")
	if comma <= 0 {
		return "", "", "", false
	}
	rest := name[comma+2:]
	marker := " hub — "
	idx := strings.Index(rest, marker)
	if idx != 2 {
		return "", "", "", false
	}
	state = rest[:idx]
	for _, r := range state {
		if r < 'A' || r > 'Z' {
			return "", "", "", false
		}
	}
	city, site = name[:comma], rest[idx+len(marker):]
	if city == "" || site == "" {
		return "", "", "", false
	}
	return city, state, site, true
}

// HubStateLabel is the hub tile's state label. A challenge stays blocked in
// the store and is named as a bot challenge on the tile.
func HubStateLabel(t Target) string {
	if t.State == StateBlocked && (isHubBotChallenge(t.Detail) || isHubBotChallenge(t.ErrorClass)) {
		return "BOT CHALLENGE"
	}
	return hubStateLabel(t.State)
}

func hubStateLabel(st State) string {
	switch st {
	case StateUp, StateUpReachability:
		return "UP"
	case StateDown:
		return "DOWN"
	case StateBlocked:
		return "BLOCKED"
	case StateDegraded:
		return "DEGRADED"
	case StateConfigError:
		return "CONFIG ERROR"
	case StateUnmeasurable:
		return "UNMEASURABLE"
	default:
		return "NO DATA"
	}
}

func isHubBotChallenge(detail string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(detail)), "challenge:")
}

func hubNeverUp(t Target) bool {
	return t.State == StateDown && t.LastUp.IsZero() && t.Stage != ""
}

// hubScoreExcluded reports an endpoint that must not set the city colour. A
// plain BLOCKED result (a filter that is not a bot challenge) still counts:
// that is a measurement of the endpoint, not a wall the monitor cannot see.
func hubScoreExcluded(t Target) bool {
	if t.Measurability == "unmeasurable" || t.State == StateUnmeasurable {
		return true
	}
	if t.State == StateBlocked && (isHubBotChallenge(t.Detail) || isHubBotChallenge(t.ErrorClass)) {
		return true
	}
	return hubNeverUp(t)
}

// ScoreHubCity picks the worst real measurement among a city's endpoints, or
// the raw state when every endpoint is excluded.
func ScoreHubCity(targets []Target) HubCityScore {
	if len(targets) == 0 {
		return HubCityScore{Worst: StateUnknown}
	}
	raw := targets[0].State
	var scored State
	have := false
	excluded := 0
	for _, t := range targets {
		if SeverityRank(t.State) < SeverityRank(raw) {
			raw = t.State
		}
		if hubScoreExcluded(t) {
			excluded++
			continue
		}
		if !have || SeverityRank(t.State) < SeverityRank(scored) {
			scored = t.State
			have = true
		}
	}
	if !have {
		label := ""
		if raw == StateBlocked {
			for _, t := range targets {
				if t.State == StateBlocked && (isHubBotChallenge(t.Detail) || isHubBotChallenge(t.ErrorClass)) {
					label = "Bot challenge"
					break
				}
			}
		}
		return HubCityScore{
			Worst: raw,
			Label: label,
			Note:  "every endpoint is a bot challenge, unmeasurable, or has never been up, so that state is the city score",
		}
	}
	if excluded > 0 && SeverityRank(scored) > SeverityRank(raw) {
		noun := "endpoints"
		if excluded == 1 {
			noun = "endpoint"
		}
		return HubCityScore{
			Worst: scored,
			Note: fmt.Sprintf("%d %s left out of the city score: a bot challenge, an unmeasurable path, or a never-up target is not a city outage",
				excluded, noun),
		}
	}
	return HubCityScore{Worst: scored}
}

// hubTileWeight mirrors the map/hub treemap area formula: severity sets the
// base and time in a bad state multiplies it. Only the relative area matters
// here, to break equal-severity city ties the same way the view does.
func hubTileWeight(st State, d time.Duration) int {
	if d < 0 {
		d = 0
	}
	base := 8 - SeverityRank(st)
	if base < 1 {
		base = 1
	}
	mult := 1.0
	switch st {
	case StateDown:
		mult = 1 + d.Minutes()/30
		if mult > 8 {
			mult = 8
		}
	case StateDegraded, StateBlocked:
		mult = 1 + d.Minutes()/120
		if mult > 3 {
			mult = 3
		}
	default:
		// Healthy, unknown and config-error states keep the base multiplier.
	}
	w := int(float64(base)*mult + 0.5)
	if w < 1 {
		w = 1
	}
	if w > 64 {
		w = 64
	}
	return w
}

func hubStateDuration(t Target, now time.Time) time.Duration {
	if t.Since.IsZero() || t.Since.After(now) {
		return 0
	}
	return now.Sub(t.Since)
}

// BuildHubs groups us/hub targets by the city/state name convention, omits
// malformed names, and orders city blocks worst-first (severity rank, then
// block area and city label) with each city's endpoints worst-first (severity
// rank, then name). The web hub view, hubs.csv, and GET /api/v1/hubs all read
// this one builder.
func BuildHubs(targets []Target, now time.Time) HubResult {
	grouped := make(map[string][]Target)
	malformed := 0
	for _, t := range targets {
		if t.Sector != "us/hub" {
			continue
		}
		city, state, _, ok := ParseHubName(t.Name)
		if !ok {
			malformed++
			continue
		}
		key := city + ", " + state
		grouped[key] = append(grouped[key], t)
	}

	cities := make([]HubCity, 0, len(grouped))
	for label, members := range grouped {
		city, state, _, _ := ParseHubName(members[0].Name)
		score := ScoreHubCity(members)
		area := 0
		for _, t := range members {
			area += hubTileWeight(t.State, hubStateDuration(t, now))
		}

		sorted := append([]Target(nil), members...)
		sort.SliceStable(sorted, func(i, j int) bool {
			ti, tj := sorted[i], sorted[j]
			ri, rj := SeverityRank(ti.State), SeverityRank(tj.State)
			if ri != rj {
				return ri < rj
			}
			return ti.Name < tj.Name
		})

		placements := make([]HubPlacement, 0, len(sorted))
		for _, t := range sorted {
			_, _, site, ok := ParseHubName(t.Name)
			if !ok {
				site = t.Name
			}
			placements = append(placements, HubPlacement{
				Target: t,
				Row: HubEndpoint{
					City: city, State: state, Site: site, ID: t.ID, Host: t.Host,
					StateLabel: HubStateLabel(t), Stage: t.Stage, ErrorClass: t.ErrorClass,
				},
			})
		}
		cities = append(cities, HubCity{
			City: city, State: state, Label: label,
			Score: score, Area: area, Endpoints: placements,
		})
	}

	sort.SliceStable(cities, func(i, j int) bool {
		a, b := cities[i], cities[j]
		oi, oj := SeverityRank(a.Score.Worst), SeverityRank(b.Score.Worst)
		if oi != oj {
			return oi < oj
		}
		if a.Area != b.Area {
			return a.Area > b.Area
		}
		return a.Label < b.Label
	})
	return HubResult{Cities: cities, Malformed: malformed}
}
