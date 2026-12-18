package web //nolint:testpackage // page tests use the existing handler fixtures

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// TestCSVExportLinksOnPages pins the visible download link beside the board,
// world, incident log, and feed event tables. The links point at the existing
// CSV routes, so no route changes are involved.
func TestCSVExportLinksOnPages(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		path     string
		ts       func(t *testing.T) string
		wantLink string
	}{
		{
			name: "board",
			path: "/board",
			ts: func(t *testing.T) string {
				t.Helper()
				return boardCSVServer(t, "", boardCSVFixture()).URL
			},
			wantLink: `<a data-testid="board-csv" href="/board.csv">Download the board snapshot (CSV)</a>`,
		},
		{
			name: "world",
			path: "/world",
			ts: func(t *testing.T) string {
				t.Helper()
				return worldCSVServer(t, "", worldCSVFixture(), nil, nil).URL
			},
			wantLink: `<a data-testid="world-csv" href="/world.csv">Download the world country summary (CSV)</a>`,
		},
		{
			name: "incidents",
			path: "/incidents",
			ts: func(t *testing.T) string {
				t.Helper()
				reader := &incidentLogReader{items: []store.Incident{{
					ID: "inc-open", OpenedAt: base, Verdict: "INCIDENT",
					Scope: "sector", ScopeValue: "airline",
					Headline: "5 of 6 targets failing",
				}}}
				return incidentCSVServer(t, "", reader).URL
			},
			wantLink: `<a data-testid="incidents-csv" href="/incidents.csv">Download the incident log (CSV)</a>`,
		},
		{
			name: "feeds",
			path: "/feeds",
			ts: func(t *testing.T) string {
				t.Helper()
				reader := &feedsCSVReader{events: []store.ExternalEvent{{
					Feed: "ioda", ExternalID: "evt-1", Kind: "outage", Severity: 0.9,
					StartedAt: base, ObservedAt: base,
				}}}
				return feedsCSVServer(t, "", reader).URL
			},
			wantLink: `<a data-testid="feeds-csv" href="/feeds.csv">Download the feed event log (CSV)</a>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := historyClient(t, true)
			tsURL := tc.ts(t)

			resp, page := historyGet(t, client, tsURL+tc.path) //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d", tc.path, resp.StatusCode)
			}
			if !strings.Contains(page, tc.wantLink) {
				t.Fatalf("GET %s is missing %q", tc.path, tc.wantLink)
			}
		})
	}
}

// TestBoardCSVLinkPreservesFilters pins the board export link to the active
// focus, country, and region selection, and follows the rendered link back
// through the CSV handler to confirm the downloaded rows match the board.
func TestBoardCSVLinkPreservesFilters(t *testing.T) {
	t.Parallel()

	ts := boardCSVServer(t, "", boardCSVFixture())
	client := historyClient(t, true)
	linkRE := regexp.MustCompile(`data-testid="board-csv" href="([^"]+)"`)

	cases := []struct {
		name     string
		path     string
		wantHref string
		wantIDs  []string
	}{
		{
			name:     "unfiltered",
			path:     "/board",
			wantHref: "/board.csv",
			wantIDs:  []string{"z-down", "a-up", "m-blocked", "k-degraded"},
		},
		{
			name:     "layout only stays plain",
			path:     "/board?group=cdn&density=comfortable",
			wantHref: "/board.csv",
			wantIDs:  []string{"z-down", "a-up", "m-blocked", "k-degraded"},
		},
		{
			name:     "focus",
			path:     "/board?focus=problems",
			wantHref: "/board.csv?focus=problems",
			wantIDs:  []string{"z-down", "k-degraded"},
		},
		{
			name:     "focus alias canonicalises",
			path:     "/board?focus=problem",
			wantHref: "/board.csv?focus=problems",
			wantIDs:  []string{"z-down", "k-degraded"},
		},
		{
			name:     "country",
			path:     "/board?country=de",
			wantHref: "/board.csv?country=DE",
			wantIDs:  []string{"a-up"},
		},
		{
			name:     "region",
			path:     "/board?region=europe",
			wantHref: "/board.csv?region=Europe",
			wantIDs:  []string{"a-up", "k-degraded"},
		},
		{
			name:     "compact region encodes and round-trips",
			path:     "/board?region=north-america",
			wantHref: "/board.csv?region=North+America",
			wantIDs:  []string{"z-down"},
		},
		{
			name:     "all filters",
			path:     "/board?group=cdn&density=comfortable&focus=problems&country=fr&region=europe",
			wantHref: "/board.csv?focus=problems&country=FR&region=Europe",
			wantIDs:  []string{"k-degraded"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, page := historyGet(t, client, ts.URL+tc.path) //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d", tc.path, resp.StatusCode)
			}

			match := linkRE.FindStringSubmatch(page)
			if len(match) != 2 {
				t.Fatalf("GET %s has no board CSV link", tc.path)
			}
			rawHref := html.UnescapeString(match[1])
			if rawHref != tc.wantHref {
				t.Fatalf("GET %s CSV href = %q, want %q", tc.path, rawHref, tc.wantHref)
			}
			wantLink := `<a data-testid="board-csv" href="` + tc.wantHref + `">Download the board snapshot (CSV)</a>`
			if !strings.Contains(html.UnescapeString(page), wantLink) {
				t.Fatalf("GET %s is missing %q", tc.path, wantLink)
			}

			csvResp, body := historyGet(t, client, ts.URL+rawHref) //nolint:bodyclose // historyBody closes it
			if csvResp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d\n%s", rawHref, csvResp.StatusCode, body)
			}
			rows := readBoardCSV(t, body)
			var got []string
			for _, row := range rows[1:] {
				got = append(got, row[0])
			}
			if strings.Join(got, ",") != strings.Join(tc.wantIDs, ",") {
				t.Fatalf("GET %s ids = %v, want %v", rawHref, got, tc.wantIDs)
			}
		})
	}
}
