package web_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
	"golang.org/x/net/html"
)

func TestAccessibilityRulesPass(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	loginPage := accessibilityPage(t, client, ts.URL+"/login")
	login(t, ts, client, testToken)
	boardPage := accessibilityPage(t, client, ts.URL+"/board")
	atlasPage := accessibilityPage(t, client, ts.URL+"/atlas")
	targetPage := accessibilityPage(t, client, ts.URL+"/targets/2")
	mapPage := accessibilityPage(t, client, ts.URL+"/map")
	hubsPage := accessibilityPage(t, client, ts.URL+"/hubs")
	worldPage := accessibilityPage(t, client, ts.URL+"/world")
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	covTS := newServerWithCoverage(t, fixture(), &fakeCoverage{cov: store.Coverage{
		Totals:  store.CoverageTotals{Total: 10, Measurable: 8},
		Sectors: []store.CoverageBucket{{Kind: "sector", Value: "airline", Total: 2, Measurable: 2}},
		BlindSpots: []store.CoverageBucket{{
			Kind: "country", Value: "NL", Total: 2, Measurable: 1,
		}},
	}})
	covClient, _ := newClient(t)
	coveragePage := accessibilityPage(t, covClient, covTS.URL+"/coverage")

	corr := &fakeCorridorStatus{statuses: []store.CorridorStatus{{
		Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		Latest:   &store.CorridorSample{CorridorID: "nyc-lon", TS: at, RTTMS: 83, OK: true},
	}}}
	corrTS := newServerWithCorridors(t, testToken, fixture(), corr, corr)
	corrClient, _ := newClient(t)
	login(t, corrTS, corrClient, testToken)
	corridorsPage := accessibilityPage(t, corrClient, corrTS.URL+"/corridors")

	feedsTS := newServerWithFeeds(t, testToken, fixture(), &fakeFeedHealth{
		states: []store.FeedState{{Feed: "statuspage", LastOKAt: at}},
		events: []store.ExternalEvent{{
			Feed: "statuspage", ExternalID: "status.twilio.com:inc-1", Kind: "statuspage",
			Severity: 0.8, StartedAt: at, ObservedAt: at,
		}},
	})
	feedsClient, _ := newClient(t)
	login(t, feedsTS, feedsClient, testToken)
	feedsPage := accessibilityPage(t, feedsClient, feedsTS.URL+"/feeds")

	healthTS := newServerWithHealth(t, testToken, fixture(), &fakeHealth{index: ihi.Index{
		Score: 82,
		Parts: []ihi.Part{{Name: "Own health", Score: 90, Weight: 0.7, At: at}},
	}})
	healthClient, _ := newClient(t)
	login(t, healthTS, healthClient, testToken)
	ihiPage := accessibilityPage(t, healthClient, healthTS.URL+"/ihi")

	diagTS := newServerWithLogs(t, testToken, fixture(), &fakeLogs{
		diag: logging.Diagnostics{Level: "INFO", RingRecords: 1, RingCapacity: 10},
		records: []logging.Record{{
			Time: at, Level: slog.LevelInfo, LevelName: "INFO", Message: "line",
		}},
	})
	diagClient, _ := newClient(t)
	login(t, diagTS, diagClient, testToken)
	diagnosticsPage := accessibilityPage(t, diagClient, diagTS.URL+"/diagnostics")

	incTS := newServerWithAccessibilityIncident(t)
	incClient, _ := newClient(t)
	login(t, incTS, incClient, testToken)
	incidentsPage := accessibilityPage(t, incClient, incTS.URL+"/incidents")
	if !strings.Contains(incidentsPage, `<link rel="alternate" type="application/atom+xml" title="Incidents" href="/incidents.atom">`) {
		t.Fatal("incidents list is missing the atom alternate link")
	}
	incidentPage := accessibilityPage(t, incClient, incTS.URL+"/incidents/inc-open")

	cases := []struct {
		name string
		page string
	}{
		{name: "board", page: boardPage},
		{name: "atlas", page: atlasPage},
		{name: "login", page: loginPage},
		{name: "target detail", page: targetPage},
		{name: "map", page: mapPage},
		{name: "hubs", page: hubsPage},
		{name: "world", page: worldPage},
		{name: "corridors", page: corridorsPage},
		{name: "coverage", page: coveragePage},
		{name: "feeds", page: feedsPage},
		{name: "ihi", page: ihiPage},
		{name: "diagnostics", page: diagnosticsPage},
		{name: "incidents list", page: incidentsPage},
		{name: "incident detail", page: incidentPage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := html.Parse(strings.NewReader(tc.page))
			if err != nil {
				t.Fatalf("parse page: %v", err)
			}
			checkAccessibilityRules(t, root)
		})
	}
}

func accessibilityPage(t *testing.T, client *http.Client, address string) string {
	t.Helper()
	resp, err := client.Get(address) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", address, resp.StatusCode)
	}
	return body(t, resp)
}

func newServerWithAccessibilityIncident(t *testing.T) *httptest.Server {
	t.Helper()
	m := board.NewMemory()
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Incidents: incidentsFixture(),
		Corroboration: &fakeCorroboration{events: []store.ExternalEvent{{
			Feed: "ioda", Kind: "outage", Country: "US", Severity: 0.8,
			StartedAt: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		}}},
		IncidentProbes: &fakeIncidentProbes{rows: []store.ProbeRow{{
			TS: time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC),
		}}},
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func checkAccessibilityRules(t *testing.T, root *html.Node) {
	t.Helper()

	var headings, mains, labels, times, headers, controls, focusables []*html.Node
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		switch n.Data {
		case "h1":
			headings = append(headings, n)
		case "main":
			mains = append(mains, n)
		case "label":
			labels = append(labels, n)
		case "time":
			times = append(times, n)
		case "th":
			headers = append(headers, n)
		case "a", "button", "input", "select", "textarea":
			if n.Data == "a" && htmlAttr(n, "href") == "" {
				return
			}
			if n.Data == "input" && htmlAttr(n, "type") == "hidden" {
				return
			}
			focusables = append(focusables, n)
			if n.Data == "input" || n.Data == "select" || n.Data == "textarea" {
				controls = append(controls, n)
			}
		}
	})

	if len(headings) != 1 {
		t.Errorf("h1 count = %d, want exactly one", len(headings))
	}
	if len(mains) != 1 || htmlAttr(mains[0], "id") == "" {
		t.Fatalf("main landmarks = %d, want one with an id", len(mains))
	}
	mainID := htmlAttr(mains[0], "id")
	if len(focusables) == 0 {
		t.Fatal("no focusable elements in the page")
	}
	first := focusables[0]
	if first.Data != "a" || htmlAttr(first, "href") != "#"+mainID || !strings.Contains(nodeText(first), "Skip") {
		t.Errorf("first tab stop = <%s href=%q text=%q>, want a skip link to #%s",
			first.Data, htmlAttr(first, "href"), nodeText(first), mainID)
	}
	for _, header := range headers {
		switch htmlAttr(header, "scope") {
		case "col", "row":
		default:
			t.Errorf("table header %q has no scope", nodeText(header))
		}
	}
	for _, stamp := range times {
		value := htmlAttr(stamp, "datetime")
		if _, err := time.Parse(time.RFC3339, value); err != nil {
			t.Errorf("time %q has invalid datetime %q: %v", nodeText(stamp), value, err)
		}
	}
	for _, control := range controls {
		id := htmlAttr(control, "id")
		if id == "" {
			t.Errorf("<%s> control has no id to label", control.Data)
			continue
		}
		labelled := false
		for _, label := range labels {
			if htmlAttr(label, "for") == id {
				labelled = true
				break
			}
		}
		if !labelled {
			t.Errorf("<%s id=%q> has no label", control.Data, id)
		}
	}
}

func eachHTMLNode(n *html.Node, visit func(*html.Node)) {
	visit(n)
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		eachHTMLNode(child, visit)
	}
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func nodeText(n *html.Node) string {
	var text strings.Builder
	var visit func(*html.Node)
	visit = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			text.WriteString(cur.Data)
		}
		for child := cur.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(n)
	return strings.TrimSpace(text.String())
}
