package web_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
	"golang.org/x/net/html"
)

func atlasFixture() *board.Memory {
	return board.NewMemory(
		board.Target{
			ID: "1", Name: "Chase", Host: "chase.com", Country: "US",
			Sector: "financial/banking", State: board.StateUp,
		},
		board.Target{
			ID: "2", Name: "United", Host: "united.com", Country: "DE",
			Sector: "airline", State: board.StateDown,
		},
		board.Target{
			ID: "3", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example",
			Country: "US", Sector: "us/hub", State: board.StateDown,
		},
	)
}

func newAtlasServer(t *testing.T, m *board.Memory) *httptest.Server {
	t.Helper()
	started := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	latest := store.CorridorSample{
		CorridorID: "nyc-lon", TS: started.Add(time.Hour),
		RTTMS: 83, Loss: 0, OK: true,
	}
	series := []store.CorridorSample{
		{CorridorID: "nyc-lon", TS: started.Add(-5 * time.Hour), RTTMS: 120, Loss: 0, OK: true},
		{CorridorID: "nyc-lon", TS: started.Add(-4 * time.Hour), RTTMS: 104, Loss: 0, OK: true},
		{CorridorID: "nyc-lon", TS: started.Add(-3 * time.Hour), RTTMS: 132, Loss: 1, OK: true},
		{CorridorID: "nyc-lon", TS: started.Add(-2 * time.Hour), RTTMS: 96, Loss: 0, OK: true},
		{CorridorID: "nyc-lon", TS: started.Add(-time.Hour), RTTMS: 108, Loss: 0, OK: true},
		latest,
	}
	corridors := &fakeCorridorStatus{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}, Latest: &latest},
			{Corridor: store.Corridor{ID: "lon-sin", From: "LON", To: "SIN"}},
		},
		series: map[string][]store.CorridorSample{"nyc-lon": series},
		endpoints: map[string][]string{
			"nyc-lon": {"www.nytimes.com:443", "www.bbc.co.uk:443"},
			"lon-sin": {"www.bbc.co.uk:443", "www.straitstimes.com:443"},
		},
	}
	feeds := &fakeFeedHealth{
		states: []store.FeedState{{Feed: "ioda-level", LastOKAt: time.Now().UTC()}},
		events: []store.ExternalEvent{{
			Feed: "ioda-level", ExternalID: "ev-1", Kind: "outage", Country: "US",
			StartedAt: started, ObservedAt: started.Add(time.Minute),
		}},
	}
	incidents := &fakeIncidentHistory{items: []store.Incident{{
		ID: "inc-1", OpenedAt: started, Scope: "country", ScopeValue: "US",
		Headline: "Path trouble", Confidence: "high",
	}}}

	h, err := web.New(web.Deps{
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:            m,
		Watcher:           m,
		Corridors:         corridors,
		CorridorEndpoints: corridors,
		Coverage:          &fakeCoverage{},
		Feeds:             feeds,
		Incidents:         incidents,
		Vantage:           "local",
		Token:             testToken,
		Version:           "test",
		StartedAt:         time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestAtlasCombinesEveryViewMapFirst(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	page := body(t, resp)

	for _, gone := range []string{
		"Everything, all tabs",
		"One map, every view",
		"A single, honest read of the network",
		"never a location claim",
		"One page, every signal",
		"Atlas is the whole application",
		`aria-label="Jump to a section"`,
		`aria-label="Atlas sections"`,
		`class="atlas-jump"`,
	} {
		if strings.Contains(page, gone) {
			t.Errorf("atlas legacy text or nav %q must not be rendered", gone)
		}
	}
	hero := strings.Index(page, `data-testid="atlas-projection"`)
	groups := strings.Index(page, `data-testid="atlas-groups"`)
	if hero < 0 || groups < 0 || hero >= groups {
		t.Errorf("map must be the focal point before the detail sections: hero=%d groups=%d", hero, groups)
	}

	for _, want := range []string{
		`data-testid="atlas"`,
		`data-testid="atlas-pin"`,
		`/static/world-projection.svg`,
		`data-testid="atlas-map-country" data-atlas-kind="Country" data-atlas-title="US"`,
		`data-testid="atlas-map-hub" data-atlas-kind="US hub label"`,
		`data-testid="atlas-map-corridor" data-atlas-kind="Corridor label"`,
		`data-testid="atlas-map-line"`,
		`data-testid="atlas-group"`,
		`data-testid="treemap"`,
		`data-testid="atlas-hub-treemap"`,
		`data-testid="corridor-row"`,
		`data-testid="atlas-corridor-spark"`,
		`collecting baseline`,
		`Direct from monitor`,
		`Each row times connections from near the first city to a`,
		`data-live-count-state="down"`,
		`data-testid="atlas-coverage"`,
		`data-testid="atlas-incident"`,
		`data-testid="incident-feed-link"`,
		`href="/incidents.atom"`,
		`<link rel="alternate" type="application/atom+xml" title="Incidents" href="/incidents.atom">`,
		`data-testid="atlas-feed"`,
		`data-testid="atlas-ihi"`,
		`data-testid="atlas-diagnostics"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("atlas page missing %q", want)
		}
	}
	if got := strings.Count(page, `data-testid="map-tile"`); got != 3 {
		t.Errorf("atlas treemap tiles = %d, want 3", got)
	}
	if got := strings.Count(page, `data-testid="atlas-map-country"`); got != 2 {
		t.Errorf("atlas country markers = %d, want 2", got)
	}
	if got := strings.Count(page, `data-testid="atlas-map-line"`); got != 2 {
		t.Errorf("atlas corridor lines = %d, want 2", got)
	}
	if got := strings.Count(page, `data-testid="corridor-row"`); got != 2 {
		t.Errorf("atlas corridor rows = %d, want 2", got)
	}
	if got := strings.Count(page, `data-testid="atlas-corridor-spark"`); got != 1 {
		t.Errorf("atlas corridor sparklines = %d, want 1", got)
	}
	// This fixture has one open incident and no maintenance reader. A resolved
	// timeline and a calendar link would be invented.
	if strings.Contains(page, `data-testid="atlas-closed-incident"`) ||
		strings.Contains(page, `data-testid="maintenance-calendar-link"`) ||
		strings.Contains(page, `text/calendar`) {
		t.Fatalf("atlas invented a closed incident or a calendar link:\n%s", page)
	}
	// With no health builder, the board omits the IHI chip. The atlas must not
	// invent one from the /ihi "not configured" note.
	if strings.Contains(page, `data-testid="atlas-ihi-chip"`) {
		t.Error("atlas added an IHI chip without a health builder; board omits it")
	}

	// Same-origin assets only: five external scripts and no inline script,
	// external references, or stylesheet import.
	if got := strings.Count(page, "<script"); got != 5 {
		t.Errorf("script tags = %d, want 5 same-origin files", got)
	}
	for _, unwanted := range []string{
		`<script>`, `src="http`, `href="http`, "@import", `onclick=`, `onload=`,
	} {
		if strings.Contains(strings.ToLower(page), unwanted) {
			t.Errorf("atlas page contains %q; assets must stay same-origin and script-free of inline code", unwanted)
		}
	}
	for _, asset := range []string{`<script src="/static/map.js" defer></script>`, `<script src="/static/age.js" defer></script>`, `<script src="/static/app.js" defer></script>`, `<script src="/static/atlas.js" defer></script>`, `<script src="/static/tips.js" defer></script>`} {
		if !strings.Contains(page, asset) {
			t.Errorf("atlas page missing %q", asset)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || strings.Contains(csp, "script-src") {
		t.Errorf("atlas CSP = %q, want self-only defaults and the bounded inline-style exception", csp)
	}
}

func TestAtlasIHINoScoreChipMatchesBoard(t *testing.T) {
	t.Parallel()

	// A health builder with no scoreable components is not "not configured":
	// the board and /ihi both state that explicitly, so the atlas chip must
	// appear with the same note rather than silently disappearing.
	ts := newServerWithHealth(t, testToken, atlasFixture(), &fakeHealth{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="atlas-ihi-chip"`) {
		t.Fatalf("atlas omitted the IHI chip for a builder with no scoreable components:\n%s", page)
	}
	if !strings.Contains(page, `title="No component could be scored yet.`) ||
		!strings.Contains(page, `Health index -`) {
		t.Fatalf("atlas IHI chip does not state the no-score note:\n%s", page)
	}
	if !strings.Contains(page, `id="atlas-ihi"`) || !strings.Contains(page, `href="#atlas-ihi"`) {
		t.Error("the no-score chip does not link to the health index section")
	}
	if !strings.Contains(page, "Higher is healthier") || !strings.Contains(page, "external outages") {
		t.Error("the no-score chip does not explain the index")
	}
}

func TestAtlasSessionProtectedAndMethodChecked(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())

	_, jar := newClient(t)
	anon := noRedirectClient(jar)
	resp, err := anon.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == http.StatusOK {
		t.Fatal("anonymous atlas read returned 200")
	}
	_ = body(t, resp)

	client, _ := newClient(t)
	login(t, ts, client, testToken)
	post, err := client.Post(ts.URL+"/atlas", "application/x-www-form-urlencoded", strings.NewReader("")) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /atlas status = %d, want 405", post.StatusCode)
	}
	_ = body(t, post)
}

func TestAtlasStatesMissingOptionalProviders(t *testing.T) {
	t.Parallel()

	// The smallest server has no coverage, incident, feed, or corridor reader.
	// The atlas must still render and say so instead of showing empty health.
	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	page := body(t, resp)
	for _, want := range []string{
		`data-testid="atlas-coverage-note"`,
		`data-testid="atlas-incidents-note"`,
		`data-testid="atlas-feeds-note"`,
		`data-testid="atlas-no-corridors"`,
		`data-testid="atlas-empty-map"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("atlas missing note %q", want)
		}
	}
	if strings.Contains(page, `data-testid="atlas-incident-feeds"`) ||
		strings.Contains(page, `incidents.atom`) {
		t.Fatalf("an unconfigured incident log advertised a feed:\n%s", page)
	}
}

func TestAtlasShowsRecentlyClosedIncidentsAndFeeds(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	history := &fakeIncidentHistory{items: []store.Incident{
		{
			ID: "inc-open", OpenedAt: opened, Scope: "sector", ScopeValue: "airline",
			Headline: "Airline targets failing", Confidence: "high",
		},
		{ID: "c-drop", OpenedAt: opened, ClosedAt: opened.Add(time.Hour), Headline: "Dropped close"},
		{ID: "c-tie-a", OpenedAt: opened, ClosedAt: opened.Add(4 * time.Hour), Headline: "Tie A"},
		{
			ID: "c-new", OpenedAt: opened, ClosedAt: opened.Add(5 * time.Hour),
			Headline: "Newest close", ClosedReason: "cluster cleared",
		},
		{ID: "c-old", OpenedAt: opened, ClosedAt: opened.Add(2 * time.Hour), Headline: "Older close"},
		{ID: "c-mid", OpenedAt: opened, ClosedAt: opened.Add(3 * time.Hour), Headline: "Middle close"},
		{ID: "c-tie-b", OpenedAt: opened, ClosedAt: opened.Add(4 * time.Hour), Headline: "Tie B"},
	}}
	m := atlasFixture()
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Incidents: history,
		Maintenance: &fakeMaintenanceReader{rows: []store.MaintenanceWindow{{
			ID: 1, Components: "dns", Reason: "switch upgrade",
			StartsAt: opened, EndsAt: opened.Add(2 * time.Hour),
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
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := elementAttr(t, page, "atlas-incident", "data-incident"); len(got) != 1 || got[0] != "inc-open" {
		t.Fatalf("open incidents = %v, want [inc-open]", got)
	}
	wantClosed := []string{"c-new", "c-tie-b", "c-tie-a", "c-mid", "c-old"}
	if got := elementAttr(t, page, "atlas-closed-incident", "data-incident"); strings.Join(got, ",") != strings.Join(wantClosed, ",") {
		t.Fatalf("closed incidents = %v, want %v", got, wantClosed)
	}
	if strings.Contains(page, "Dropped close") {
		t.Fatal("the sixth closed incident was rendered")
	}
	for _, want := range []string{
		"cluster cleared",
		"Closed incidents stay on the timeline",
		"Showing the 5 most recently closed",
		`data-testid="incident-feed-link"`,
		`href="/incidents.atom"`,
		`data-testid="maintenance-calendar-link"`,
		`href="/maintenance.ics"`,
		`<link rel="alternate" type="application/atom+xml" title="Incidents" href="/incidents.atom">`,
		`<link rel="alternate" type="text/calendar" title="Maintenance" href="/maintenance.ics">`,
		`data-utc="2026-11-17 17:00"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("atlas missing %q", want)
		}
	}
}

func elementAttr(t *testing.T, page, testid, attr string) []string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse page: %v", err)
	}
	var got []string
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type == html.ElementNode && htmlAttr(n, "data-testid") == testid {
			got = append(got, htmlAttr(n, attr))
		}
	})
	return got
}

func TestAtlasIsTheRootAndBrowsersLeaveLegacyPages(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, jar := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, `data-testid="atlas"`) {
		t.Fatalf("root is not the atlas: status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="atlas-live"`,
		`data-testid="atlas-stat-rail"`,
		`class="atlas-stat-label"`,
		`data-testid="atlas-detail"`,
		`data-testid="board"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("root atlas missing %q", want)
		}
	}
	for _, gone := range []string{
		`data-testid="atlas-search"`,
		`id="atlas-filter"`,
		`Filter Atlas`,
		`data-testid="atlas-pin-link"`,
		`Open the full view`,
		`data-atlas-href`,
		`data-filtered`,
	} {
		if strings.Contains(page, gone) {
			t.Errorf("root atlas still has removed control %q", gone)
		}
	}

	anon := noRedirectClient(jar)
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/map", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	redir, err := anon.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, redir)
	if redir.StatusCode != http.StatusSeeOther || redir.Header.Get("Location") != "/" {
		t.Errorf("browser /map status=%d location=%q, want 303 /", redir.StatusCode, redir.Header.Get("Location"))
	}

	req, err = http.NewRequest(http.MethodGet, ts.URL+"/map", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json")
	legacy, err := anon.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, legacy)
	if legacy.StatusCode != http.StatusOK {
		t.Errorf("non-browser /map status=%d, want 200", legacy.StatusCode)
	}
}

func TestAtlasIHILinkTargetsTheExplanation(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	ts := newServerWithHealth(t, testToken, fixture(), &fakeHealth{index: ihi.Index{
		Score: 82.4,
		Parts: []ihi.Part{{Name: "Own health", Score: 90, Weight: 1, At: at}},
	}})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	root, err := html.Parse(strings.NewReader(body(t, resp)))
	if err != nil {
		t.Fatal(err)
	}

	var section *html.Node
	var links []*html.Node
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		if htmlAttr(n, "id") == "atlas-ihi" {
			section = n
		}
		if n.Data == "a" && htmlAttr(n, "href") == "#atlas-ihi" {
			links = append(links, n)
		}
	})
	if section == nil {
		t.Fatal("no element has id atlas-ihi, so the health index link goes nowhere")
	}
	if len(links) < 2 {
		t.Fatalf("links to #atlas-ihi = %d, want the top-bar Index link and the summary chip", len(links))
	}
	explainer := ""
	eachHTMLNode(section, func(n *html.Node) {
		if n.Type == html.ElementNode && htmlAttr(n, "data-testid") == "atlas-ihi-explainer" {
			explainer = nodeText(n)
		}
	})
	for _, phrase := range []string{"Higher is healthier", "external outages", "does not open an incident"} {
		if !strings.Contains(explainer, phrase) {
			t.Errorf("explanation %q missing %q", explainer, phrase)
		}
	}
	for _, link := range links {
		if !strings.Contains(nodeText(link), "Health index") {
			continue // the compact top-bar link says "Index"
		}
		title := htmlAttr(link, "title")
		for _, phrase := range []string{"Higher is healthier", "external outages"} {
			if !strings.Contains(title, phrase) {
				t.Errorf("tooltip %q missing %q", title, phrase)
			}
		}
		if !strings.Contains(strings.ToLower(htmlAttr(link, "aria-label")), "higher is healthier") {
			t.Errorf("accessible name %q does not say how to read the score", htmlAttr(link, "aria-label"))
		}
		if !strings.Contains(nodeText(link), "Health index") {
			t.Errorf("link text %q is not a plain-language label", nodeText(link))
		}
	}
}

func TestAtlasInPageAnchorsResolve(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	root, err := html.Parse(strings.NewReader(body(t, resp)))
	if err != nil {
		t.Fatal(err)
	}

	ids := make(map[string]bool)
	var links []*html.Node
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		if id := htmlAttr(n, "id"); id != "" {
			ids[id] = true
		}
		if n.Data == "a" && strings.HasPrefix(htmlAttr(n, "href"), "#") {
			links = append(links, n)
		}
	})

	for _, link := range links {
		target := strings.TrimPrefix(htmlAttr(link, "href"), "#")
		if target == "" {
			continue
		}
		if !ids[target] {
			t.Errorf("in-page link %q points to #%s, which has no id target", nodeText(link), target)
		}
	}

	// Every Atlas section named by the page's own links and labels needs an
	// anchor, not only the corridor and health index sections.
	for _, id := range []string{
		"atlas-summary", "atlas-attention", "atlas-projection", "atlas-board",
		"atlas-targets", "atlas-world", "atlas-hubs", "atlas-corridors",
		"atlas-ihi", "atlas-coverage", "atlas-feeds", "atlas-diagnostics",
		"atlas-incidents",
	} {
		if !ids[id] {
			t.Errorf("Atlas section %q has no id anchor", id)
		}
	}
}

func TestAtlasStatLabelsIncludeTheLongStates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ts := newAtlasServer(t, board.NewMemory(
		board.Target{ID: "up", Name: "Up", Host: "up.example", Country: "US", Sector: "cloud", State: board.StateUp},
		board.Target{
			ID: "reach", Name: "Reach", Host: "reach.example", Country: "DE", Sector: "cloud",
			State: board.StateUpReachability,
		},
		board.Target{
			ID: "unm", Name: "Unm", Host: "unm.example", Country: "BR", Sector: "cloud",
			State: board.StateBlocked, Measurability: "unmeasurable",
		},
		board.Target{
			ID: "q", Name: "Never", Host: "never.example", Country: "US", Sector: "cloud",
			State: board.StateDown, Stage: "http",
		},
		board.Target{
			ID: "down", Name: "Down", Host: "down.example", Country: "GB", Sector: "airline",
			State: board.StateDown, Stage: "http", LastUp: now,
		},
	))
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	for _, want := range []string{
		`<span class="atlas-stat-label">Up (reachability only)</span>`,
		`<span class="atlas-stat-label">Unmeasurable</span>`,
		`<span class="atlas-stat-label">Quarantined</span>`,
		`<span class="atlas-stat-label">Down</span>`,
		`data-testid="atlas-stat-up_reachability"`,
		`data-testid="atlas-stat-unmeasurable"`,
		`data-testid="atlas-stat-quarantined"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("atlas stat rail missing %q", want)
		}
	}
}

func TestGroupSwitchScriptKeepsPlace(t *testing.T) {
	t.Parallel()

	atlasJS, err := os.ReadFile("static/atlas.js")
	if err != nil {
		t.Fatal(err)
	}
	appJS, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`a[data-group], a[data-atlas-group]`,
		"history.replaceState",
		"preventDefault",
		"preventScroll",
		"netweather:board-updated",
		`[data-testid="atlas-board"]`,
		`[data-testid="atlas-targets"]`,
	} {
		if !strings.Contains(string(atlasJS), want) {
			t.Errorf("atlas.js missing %q", want)
		}
	}
	if !strings.Contains(string(appJS), "netweather:board-updated") || !strings.Contains(string(appJS), "function indexTiles") {
		t.Error("app.js does not rebind tiles after an in-place group change")
	}
}

func TestAtlasAssetsDropTheFilterAndFullView(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"static/app.css", "static/atlas.js", "templates/atlas.html"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, gone := range []string{
			"atlas-search", "atlas-filter", "atlas-pin-link", "data-filtered",
			"Open the full view", "Filter Atlas",
		} {
			if strings.Contains(text, gone) {
				t.Errorf("%s still contains %q", path, gone)
			}
		}
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".atlas-stat-label",
		"width: max-content",
		"overflow-wrap: anywhere",
		"justify-content: flex-end",
		"justify-content: flex-start",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css missing %q", want)
		}
	}
}

func TestAtlasAndSummaryChipsWrapInsideTheirBoxes(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	rule := func(selector string) string {
		t.Helper()
		start := strings.Index(css, selector+" {")
		if start < 0 {
			t.Fatalf("app.css has no rule for %q", selector)
		}
		start += len(selector) + 1
		end := strings.IndexByte(css[start:], '}')
		if end < 0 {
			t.Fatalf("app.css rule for %q has no close brace", selector)
		}
		return css[start : start+end]
	}

	for _, tc := range []struct {
		selector string
		want     []string
	}{
		{
			selector: ".live-pill, .atlas-bar > .verdict, .atlas-bar > .ihi-chip, .atlas-brand-tag",
			want:     []string{"flex: 0 0 auto", "min-width: 0", "max-width: 100%", "overflow-wrap: anywhere"},
		},
		{
			selector: ".atlas-bar > .muted",
			want:     []string{"min-width: 0", "max-width: 100%", "overflow-wrap: anywhere"},
		},
		{
			selector: ".chip",
			want:     []string{"display: inline-flex", "min-width: 0", "max-width: 100%", "overflow-wrap: anywhere"},
		},
		{
			selector: ".chip .label",
			want:     []string{"min-width: 0", "overflow-wrap: anywhere"},
		},
	} {
		block := rule(tc.selector)
		for _, want := range tc.want {
			if !strings.Contains(block, want) {
				t.Errorf("rule %q missing %q", tc.selector, want)
			}
		}
	}
}
