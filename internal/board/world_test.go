package board_test

import (
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestSummarizeCountriesWorstFirstWithEvidence(t *testing.T) {
	t.Parallel()

	targets := []board.Target{
		{ID: "1", Country: " us ", State: board.StateUp},
		{ID: "2", Country: "US", State: board.StateDown},
		{ID: "3", Country: "US", State: board.StateDegraded},
		{ID: "4", Country: "DE", State: board.StateBlocked},
		{ID: "5", Country: "AU", State: board.StateUp},
		{ID: "6", Country: "", State: board.StateDown},
	}
	overlay := map[string]store.ExternalEvent{
		"US": {Feed: "ioda", Kind: "outage", Severity: 0.87},
	}
	levels := map[string]store.CountryLevel{
		"US": {Country: "US", Level: 0.92, Score: 56448000, Source: "ioda-summary"},
		"DE": {Country: "DE", Level: 0.50, Score: 1234, Source: "ioda-summary"},
	}

	rows := board.SummarizeCountries(targets, overlay, levels)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 learned countries: %+v", len(rows), rows)
	}
	order := []string{rows[0].Code, rows[1].Code, rows[2].Code}
	if strings.Join(order, ",") != "US,DE,AU" {
		t.Fatalf("order = %v, want worst-first US,DE,AU", order)
	}

	us := rows[0]
	if us.Count != 3 || us.Worst != board.StateDown || us.Healthy {
		t.Fatalf("US summary = %+v", us)
	}
	if us.Counts[board.StateDown] != 1 || us.Counts[board.StateDegraded] != 1 ||
		us.Counts[board.StateUp] != 1 || us.Counts[board.StateBlocked] != 0 {
		t.Fatalf("US counts = %+v", us.Counts)
	}
	if us.Feed != "ioda outage" || us.FeedSeverity != "0.87" ||
		us.FeedLevel != "0.92" || us.FeedLevelSrc != "ioda-summary" ||
		us.FeedLevelRaw != "56.4M" {
		t.Fatalf("US evidence = %+v", us)
	}

	de := rows[1]
	if de.Feed != "" || de.FeedSeverity != "" || de.FeedLevel != "0.50" ||
		de.FeedLevelRaw != "1.2K" {
		t.Fatalf("DE summary = %+v; feed must not leak across countries", de)
	}

	au := rows[2]
	if au.Worst != board.StateUp || !au.Healthy || au.FeedLevel != "" {
		t.Fatalf("AU summary = %+v", au)
	}
}

func TestSummarizeCountriesEmptyRequiresLearnedCode(t *testing.T) {
	t.Parallel()

	rows := board.SummarizeCountries([]board.Target{
		{ID: "1", Country: "", State: board.StateDown},
		{ID: "2", Country: "  ", State: board.StateUp},
	}, nil, nil)
	if len(rows) != 0 {
		t.Fatalf("rows = %+v, want none without a learned country", rows)
	}
}

func TestFormatCountryScoreScalesMagnitude(t *testing.T) {
	t.Parallel()

	cases := map[float64]string{
		0:             "0",
		999:           "999",
		1500:          "1.5K",
		1_500_000:     "1.5M",
		15_000_000:    "15.0M",
		1_500_000_000: "1.5B",
	}
	for value, want := range cases {
		if got := board.FormatCountryScore(value); got != want {
			t.Errorf("FormatCountryScore(%v) = %q, want %q", value, got, want)
		}
	}
}
