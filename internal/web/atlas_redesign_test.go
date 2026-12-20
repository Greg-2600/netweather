package web_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
	"golang.org/x/net/html"
)

// TestAtlasLandingSectionOrder pins the approved top-to-bottom reading order of
// the signed-in landing page. Each section keeps a stable id so the top bar can
// link to it.
func TestAtlasLandingSectionOrder(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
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

	order := []string{
		"atlas-summary",
		"atlas-attention",
		"atlas-projection",
		"atlas-board",
		"atlas-targets",
		"atlas-world",
		"atlas-hubs",
		"atlas-corridors",
		"atlas-ihi",
		"atlas-coverage",
		"atlas-feeds",
		"atlas-diagnostics",
	}
	last := -1
	for _, id := range order {
		at := strings.Index(page, `id="`+id+`"`)
		if at < 0 {
			t.Errorf("landing page has no section id %q", id)
			continue
		}
		if at <= last {
			t.Errorf("section %q is out of order (offset %d after %d)", id, at, last)
		}
		last = at
	}
	for _, gone := range []string{`id="atlas-glance"`, `id="atlas-map"`, `class="atlas-embedded-board"`} {
		if strings.Contains(page, gone) {
			t.Errorf("landing page still has the retired marker %q", gone)
		}
	}
}

// TestAtlasEmbeddedBoardGoneAndOnePill checks the two removals that make the
// page smaller and calmer: the duplicate embedded board is gone, and the live
// pill and verdict badge are combined into one status pill.
func TestAtlasEmbeddedBoardGoneAndOnePill(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if strings.Contains(page, "atlas-embedded-board") {
		t.Fatal("the bottom embedded board is still rendered on the atlas page")
	}
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	pills := 0
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type == html.ElementNode && atlasHasClass(n, "status-pill") {
			pills++
		}
	})
	if pills != 1 {
		t.Fatalf("status pills = %d, want exactly one", pills)
	}
	if got := strings.Count(page, `data-testid="atlas-live"`); got != 1 {
		t.Errorf("atlas-live markers = %d, want 1", got)
	}
}

// TestAtlasZeroCountTilesHidden checks that a state with no targets gets no
// count tile. Counts are built from non-zero states, and the live script hides
// any tile that later reaches zero.
func TestAtlasZeroCountTilesHidden(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, board.NewMemory(board.Target{
		ID: "up", Name: "Up", Host: "up.example", Sector: "cloud", State: board.StateUp,
	}))
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="atlas-stat-up"`) {
		t.Fatal("the non-zero up tile is missing")
	}
	for _, state := range []string{
		"down", "degraded", "blocked", "unknown", "unmeasurable",
		"quarantined", "config_error",
	} {
		if strings.Contains(page, `data-testid="atlas-stat-`+state+`"`) {
			t.Errorf("zero-count %s tile was rendered", state)
		}
	}

	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode || htmlAttr(n, "data-live-count-state") == "" {
			return
		}
		var count string
		eachHTMLNode(n, func(cur *html.Node) {
			if count == "" && cur.Type == html.ElementNode && cur.Data == "b" {
				count = nodeText(cur)
			}
		})
		if count == "0" {
			t.Errorf("visible %s count tile renders zero", htmlAttr(n, "data-live-count-state"))
		}
	})
}

// TestAtlasMoreSectionsAreClosedDetails checks that Coverage, Feeds, and
// Diagnostics stay quiet until asked for, and that each points at its full page.
func TestAtlasMoreSectionsAreClosedDetails(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []struct {
		id   string
		href string
	}{
		{id: "atlas-coverage", href: "/coverage"},
		{id: "atlas-feeds", href: "/feeds"},
		{id: "atlas-diagnostics", href: "/diagnostics"},
	} {
		var section *html.Node
		eachHTMLNode(root, func(n *html.Node) {
			if n.Type == html.ElementNode && htmlAttr(n, "id") == want.id {
				section = n
			}
		})
		if section == nil {
			t.Errorf("section %q is missing", want.id)
			continue
		}
		if section.Data != "details" {
			t.Errorf("%q is <%s>, want a <details>", want.id, section.Data)
		}
		if htmlAttr(section, "open") != "" {
			t.Errorf("%q starts open, want it collapsed", want.id)
		}
		found := false
		eachHTMLNode(section, func(n *html.Node) {
			if n.Type == html.ElementNode && n.Data == "a" && htmlAttr(n, "href") == want.href {
				found = true
			}
		})
		if !found {
			t.Errorf("%q has no link to %s", want.id, want.href)
		}
	}
}

// TestAtlasCoverageTrendIsInlineSVGNotBlocks pins the coverage history shape:
// the server ships an inline SVG polyline and one point per day, and no block
// characters. atlas.js fills the line and the date labels.
func TestAtlasCoverageTrendIsInlineSVGNotBlocks(t *testing.T) {
	t.Parallel()

	cov := &fakeCoverage{cov: store.Coverage{Totals: store.CoverageTotals{Total: 100, Measurable: 80}}}
	trend := &fakeCoverageHistory{points: []store.CoveragePoint{
		{Bucket: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), Scope: "global", Total: 100, Measurable: 100},
		{Bucket: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), Scope: "global", Total: 100, Measurable: 80},
		{Bucket: time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), Scope: "global", Total: 100, Measurable: 90},
	}}
	ts := newServerWithCoverageTrend(t, fixture(), cov, trend)
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="atlas-trend"`,
		`<svg class="trend-svg"`,
		`<polyline class="trend-line"`,
		`data-day="2026-11-15"`,
		`data-day="2026-11-16"`,
		`data-day="2026-11-17"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("coverage trend missing %q", want)
		}
	}
	for _, block := range []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"} {
		if strings.Contains(page, block) {
			t.Errorf("coverage trend still renders block character %q", block)
		}
	}
}
