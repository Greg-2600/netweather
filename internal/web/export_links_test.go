package web //nolint:testpackage // page tests use the existing handler fixtures

import (
	"net/http"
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
