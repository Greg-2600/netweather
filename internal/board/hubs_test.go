package board_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestParseHubName(t *testing.T) {
	t.Parallel()

	city, state, site, ok := board.ParseHubName("Dallas, TX hub — Site One")
	if !ok || city != "Dallas" || state != "TX" || site != "Site One" {
		t.Fatalf("ParseHubName(valid) = %q %q %q %v", city, state, site, ok)
	}
	for _, name := range []string{
		"",
		"Dallas",
		"Dallas, tx hub — Site",
		"Dallas, TX site — Site",
		"Dallas, TX hub — ",
		", TX hub — Site",
	} {
		if _, _, _, ok := board.ParseHubName(name); ok {
			t.Fatalf("ParseHubName(%q) accepted a malformed name", name)
		}
	}
}

func TestHubStateLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   board.Target
		want string
	}{
		{"up", board.Target{State: board.StateUp}, "UP"},
		{"reachability", board.Target{State: board.StateUpReachability}, "UP"},
		{"down", board.Target{State: board.StateDown}, "DOWN"},
		{"plain blocked", board.Target{State: board.StateBlocked}, "BLOCKED"},
		{"bot challenge", board.Target{State: board.StateBlocked, Detail: "challenge: header:x-amzn-waf-action"}, "BOT CHALLENGE"},
		{"degraded", board.Target{State: board.StateDegraded}, "DEGRADED"},
		{"config", board.Target{State: board.StateConfigError}, "CONFIG ERROR"},
		{"unmeasurable", board.Target{State: board.StateUnmeasurable}, "UNMEASURABLE"},
		{"unknown", board.Target{State: board.StateUnknown}, "NO DATA"},
	}
	for _, tc := range cases {
		if got := board.HubStateLabel(tc.in); got != tc.want {
			t.Errorf("%s label = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestScoreHubCityIgnoresNonOutages(t *testing.T) {
	t.Parallel()

	up := board.Target{ID: "up", State: board.StateUp, Stage: "http", LastUp: time.Now()}
	down := board.Target{ID: "down", State: board.StateDown, Stage: "http", LastUp: time.Now(), ErrorClass: "http_timeout"}
	never := board.Target{ID: "never", State: board.StateDown, Stage: "http"}
	wall := board.Target{ID: "wall", State: board.StateBlocked, Detail: "challenge: header:x-amzn-waf-action", HTTPStatus: 202}
	plain := board.Target{ID: "plain", State: board.StateBlocked, Detail: "forbidden (403)", HTTPStatus: 403}
	blind := board.Target{ID: "blind", State: board.StateBlocked, Measurability: "unmeasurable"}

	cases := []struct {
		name  string
		in    []board.Target
		worst board.State
		label string
		note  string
	}{
		{"empty", nil, board.StateUnknown, "", ""},
		{"up only", []board.Target{up}, board.StateUp, "", ""},
		{"bot wall does not paint a healthy city", []board.Target{wall, up}, board.StateUp, "", "1 endpoint left out"},
		{"only a bot wall keeps that state", []board.Target{wall}, board.StateBlocked, "Bot challenge", "every endpoint is a bot challenge"},
		{"a real down still wins over a wall", []board.Target{wall, down}, board.StateDown, "", ""},
		{"never-up does not paint a healthy city", []board.Target{never, up}, board.StateUp, "", "1 endpoint left out"},
		{"only never-up stays down", []board.Target{never}, board.StateDown, "", "every endpoint is a bot challenge"},
		{"plain blocked still paints the city", []board.Target{plain, up}, board.StateBlocked, "", ""},
		{"unmeasurable does not paint a healthy city", []board.Target{blind, up}, board.StateUp, "", "1 endpoint left out"},
		{"two exclusions pluralise", []board.Target{wall, never, up}, board.StateUp, "", "2 endpoints left out"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := board.ScoreHubCity(tc.in)
			if got.Worst != tc.worst || got.Label != tc.label {
				t.Fatalf("score = state %q label %q, want state %q label %q",
					got.Worst, got.Label, tc.worst, tc.label)
			}
			if tc.note == "" && got.Note != "" {
				t.Fatalf("note = %q, want none", got.Note)
			}
			if tc.note != "" && !strings.Contains(got.Note, tc.note) {
				t.Fatalf("note = %q, want it to contain %q", got.Note, tc.note)
			}
			if got.Text() == "" {
				t.Fatal("Text() is empty")
			}
		})
	}
}

func TestBuildHubsOrdersPlacedEndpoints(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	targets := []board.Target{
		{ID: "aus-up", Name: "Austin, TX hub — city portal", Host: "aus.example", Sector: "us/hub", State: board.StateUp},
		{ID: "bad", Name: "Malformed hub name", Host: "bad.example", Sector: "us/hub", State: board.StateDown},
		{ID: "chi-portal", Name: "Chicago, IL hub — city portal", Host: "chi.example", Sector: "us/hub", State: board.StateBlocked, ErrorClass: "forbidden"},
		{ID: "bos-portal", Name: "Boston, MA hub — city portal", Host: "bos.example", Sector: "us/hub", State: board.StateBlocked, ErrorClass: "challenge: header:x-amzn-waf-action"},
		{ID: "chi-airport", Name: "Chicago, IL hub — ORD airport", Host: "chi-airport.example", Sector: "us/hub", State: board.StateUp},
		{ID: "bos-up", Name: "Boston, MA hub — ferry", Host: "bos-up.example", Sector: "us/hub", State: board.StateUp},
		{ID: "bos-airport", Name: "Boston, MA hub — airport", Host: "bos-airport.example", Sector: "us/hub", State: board.StateDown, Stage: "http", ErrorClass: "http_timeout", LastUp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		{ID: "other", Name: "Chase", Host: "chase.example", Sector: "financial/banking", State: board.StateDown},
	}
	result := board.BuildHubs(targets, now)
	if result.Malformed != 1 {
		t.Fatalf("malformed = %d, want 1", result.Malformed)
	}
	rows := result.Rows()
	wantIDs := []string{
		"bos-airport", "bos-portal", "bos-up",
		"chi-portal", "chi-airport",
		"aus-up",
	}
	if len(rows) != len(wantIDs) {
		t.Fatalf("rows = %#v, want %d placed endpoints", rows, len(wantIDs))
	}
	for i, want := range wantIDs {
		if rows[i].ID != want {
			t.Fatalf("row %d id = %q, want %q", i, rows[i].ID, want)
		}
	}
	if rows[0].City != "Boston" || rows[0].State != "MA" || rows[0].Site != "airport" ||
		rows[0].StateLabel != "DOWN" {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[1].StateLabel != "BOT CHALLENGE" {
		t.Fatalf("bot challenge label = %q", rows[1].StateLabel)
	}

	// Equal-severity cities break ties by duration-weighted area, then label.
	tie := board.BuildHubs([]board.Target{
		{ID: "short", Name: "Alpha, NY hub — a", Sector: "us/hub", State: board.StateDown, Since: now.Add(-time.Minute)},
		{ID: "long", Name: "Beta, NY hub — b", Sector: "us/hub", State: board.StateDown, Since: now.Add(-2 * time.Hour)},
		{ID: "same-a", Name: "Aardvark, NY hub — a", Sector: "us/hub", State: board.StateUp},
		{ID: "same-b", Name: "Zebra, NY hub — b", Sector: "us/hub", State: board.StateUp},
	}, now)
	var labels []string
	for _, city := range tie.Cities {
		labels = append(labels, city.Label)
	}
	if got := strings.Join(labels, ","); got != "Beta, NY,Alpha, NY,Aardvark, NY,Zebra, NY" {
		t.Fatalf("city order = %q", got)
	}
}
