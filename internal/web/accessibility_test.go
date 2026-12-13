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
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	targetTS := newServerWithSeries(t, testToken, fixture(), &fakeSeries{byResolution: map[string][]store.Rollup{
		"1h": {{Bucket: time.Now().UTC().Add(-time.Hour), N: 1, Up: 1}},
		"1d": {{Bucket: day, N: 4, Up: 4}},
	}})
	targetClient, _ := newClient(t)
	login(t, targetTS, targetClient, testToken)
	targetPage := accessibilityPage(t, targetClient, targetTS.URL+"/targets/2")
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
	if !strings.Contains(incidentsPage, `<link rel="alternate" type="text/calendar" title="Maintenance" href="/maintenance.ics">`) {
		t.Fatal("incidents list is missing the maintenance calendar link")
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
			if tc.name == "target detail" {
				checkDailyUptimeStrip(t, root)
			}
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

func checkDailyUptimeStrip(t *testing.T, root *html.Node) {
	t.Helper()

	var strips, cells []*html.Node
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		switch htmlAttr(n, "data-testid") {
		case "uptime-days":
			strips = append(strips, n)
		case "uptime-day":
			cells = append(cells, n)
		}
	})
	if len(strips) != 1 {
		t.Fatalf("uptime strips = %d, want 1", len(strips))
	}
	if htmlAttr(strips[0], "aria-label") == "" {
		t.Error("uptime strip has no accessible name")
	}
	if len(cells) != 30 {
		t.Fatalf("uptime day cells = %d, want 30", len(cells))
	}

	var noData, judged int
	for _, cell := range cells {
		if cell.Data != "button" || htmlAttr(cell, "type") != "button" {
			t.Errorf("uptime day is <%s type=%q>, want a button", cell.Data, htmlAttr(cell, "type"))
		}
		label := htmlAttr(cell, "aria-label")
		if label == "" || htmlAttr(cell, "title") != label {
			t.Errorf("label = %q, title = %q, want both to carry the date and the result", label, htmlAttr(cell, "title"))
		}
		if len(label) < 10 {
			t.Errorf("label %q has no date", label)
			continue
		}
		if _, err := time.Parse("2006-01-02", label[:10]); err != nil || !strings.Contains(label, " UTC, ") {
			t.Errorf("label %q does not start with a UTC date", label)
		}
		state := htmlAttr(cell, "data-state")
		switch state {
		case "up", "degraded", "down":
			if !strings.Contains(label, ", "+state+", ") || !strings.Contains(label, "%") {
				t.Errorf("state %s label = %q, want the state and a percentage", state, label)
			}
			judged++
		case "nodata":
			if !strings.Contains(label, "no data") || strings.Contains(label, "%") || strings.Contains(htmlAttr(cell, "class"), "uptime-day-up") {
				t.Errorf("no-data cell label = %q class = %q", label, htmlAttr(cell, "class"))
			}
			noData++
		default:
			t.Errorf("uptime day state %q", state)
		}
		if htmlAttr(cell, "style") != "" {
			t.Errorf("uptime day %q has an inline style", label)
		}
		var tip, stamp *html.Node
		eachHTMLNode(cell, func(n *html.Node) {
			if n.Type != html.ElementNode || n == cell {
				return
			}
			if n.Data == "script" {
				t.Errorf("uptime day %q contains a script", label)
			}
			if htmlAttr(n, "style") != "" {
				t.Errorf("uptime day %q child <%s> has an inline style", label, n.Data)
			}
			if htmlAttr(n, "role") == "tooltip" {
				tip = n
			}
			if n.Data == "time" {
				stamp = n
			}
		})
		if tip == nil || nodeText(tip) != label {
			got := ""
			if tip != nil {
				got = nodeText(tip)
			}
			t.Errorf("tooltip for %q = %q", label, got)
		}
		if stamp == nil {
			t.Errorf("uptime day %q has no time element", label)
			continue
		}
		if _, err := time.Parse(time.RFC3339, htmlAttr(stamp, "datetime")); err != nil {
			t.Errorf("uptime day %q datetime: %v", label, err)
		}
	}
	if noData == 0 || judged == 0 {
		t.Errorf("no-data cells = %d, judged cells = %d, want both", noData, judged)
	}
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
