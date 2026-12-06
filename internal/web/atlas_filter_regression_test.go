package web_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// TestAtlasHasNoDeadFilterBox is the regression guard for #111.
//
// Atlas used to render a "Filter groups, countries, targets, feeds…" search
// box in its header. atlas.js only hid a handful of below-the-fold rows and
// tiles; it never touched the map, stat rail, corridor lines, or headings,
// showed no match count or empty-state message, and did not scroll to a hit.
// Typing on the visible page therefore often changed nothing, so the box
// looked dead. The fix removes the markup, the filter script and "/" focus
// shortcut, and the styles that only existed for it, while keeping the rest of
// the Atlas header and the in-page detail dialog.
func TestAtlasHasNoDeadFilterBox(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("atlas status = %d, want 200", resp.StatusCode)
	}

	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		switch htmlAttr(n, "data-testid") {
		case "atlas-search":
			t.Error("atlas still renders the removed filter search box")
		case "atlas-filter":
			t.Error("atlas still renders the removed filter input id")
		}
		if htmlAttr(n, "id") == "atlas-filter" {
			t.Error("atlas still renders the removed filter input")
		}
		if n.Data == "input" && strings.EqualFold(htmlAttr(n, "type"), "search") {
			t.Error("atlas still renders a search input")
		}
		if strings.Contains(strings.ToLower(htmlAttr(n, "placeholder")), "filter groups") {
			t.Errorf("atlas still advertises the removed filter: %q", htmlAttr(n, "placeholder"))
		}
		if n.Data == "label" && strings.Contains(strings.ToLower(nodeText(n)), "filter atlas") {
			t.Error("atlas still renders the removed filter label")
		}
	})

	// Keep the rest of the header: removing the dead control must not take the
	// brand, connection state, or version with it.
	for _, want := range []string{
		`class="brand"`,
		`data-testid="atlas-live"`,
		`data-testid="version"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("atlas header lost %q while removing the filter", want)
		}
	}

	atlasJS, err := os.ReadFile("static/atlas.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(atlasJS)
	for _, gone := range []string{
		"atlas-search", "atlas-filter", "data-filtered",
		`ev.key === "/"`, "Filter groups, countries",
	} {
		if strings.Contains(js, gone) {
			t.Errorf("atlas.js still contains removed filter code %q", gone)
		}
	}
	// The filter shared an IIFE with the detail dialog; that useful code must
	// stay so removing the box does not also break in-page details.
	for _, want := range []string{
		`[data-testid="atlas-detail"]`,
		`[data-testid="atlas-detail-body"]`,
		`[data-testid="atlas-detail-close"]`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("atlas.js lost the detail dialog code %q", want)
		}
	}

	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{".atlas-search", `[data-filtered`} {
		if strings.Contains(string(css), gone) {
			t.Errorf("app.css still styles the removed filter via %q", gone)
		}
	}
}
