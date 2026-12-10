package web_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
	"golang.org/x/net/html"
)

// atlasBoardFleet has one mixed sector with more up targets than the collapse
// threshold, so the up tiles sit behind a closed <details> and the sector
// summary still has to carry member favicons. DE has artwork, XN does not, and
// one target has no learned country at all.
func atlasBoardFleet() *board.Memory {
	targets := []board.Target{
		{ID: "de", Name: "German", Host: "de.example", Sector: "airline", Country: "DE", State: board.StateDown},
		{ID: "xn", Name: "IDN", Host: "xn.example", Sector: "airline", Country: "XN", State: board.StateUp},
		{ID: "none", Name: "No country", Host: "none.example", Sector: "airline", State: board.StateUp},
		{ID: "us", Name: "American", Host: "us.example", Sector: "airline", Country: "US", State: board.StateUp},
		{ID: "fr", Name: "French", Host: "fr.example", Sector: "airline", Country: "FR", State: board.StateUp},
		{ID: "gb", Name: "British", Host: "gb.example", Sector: "airline", Country: "GB", State: board.StateUp},
		{ID: "br", Name: "Brazilian", Host: "br.example", Sector: "airline", Country: "BR", State: board.StateUp},
		{ID: "jp", Name: "Japanese", Host: "jp.example", Sector: "airline", Country: "JP", State: board.StateUp},
		{ID: "ca", Name: "Canadian", Host: "ca.example", Sector: "airline", Country: "CA", State: board.StateUp},
	}
	return board.NewMemory(targets...)
}

func atlasHTML(t *testing.T, path string, m *board.Memory) *html.Node {
	t.Helper()

	ts := newAtlasServer(t, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", path, resp.StatusCode)
	}
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return root
}

func atlasNodes(root *html.Node, testID string) []*html.Node {
	var out []*html.Node
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type == html.ElementNode && htmlAttr(n, "data-testid") == testID {
			out = append(out, n)
		}
	})
	return out
}

func atlasDescendants(n *html.Node, testID string) []*html.Node {
	var out []*html.Node
	eachHTMLNode(n, func(cur *html.Node) {
		if cur != n && cur.Type == html.ElementNode && htmlAttr(cur, "data-testid") == testID {
			out = append(out, cur)
		}
	})
	return out
}

func atlasHasClass(n *html.Node, class string) bool {
	for _, field := range strings.Fields(htmlAttr(n, "class")) {
		if field == class {
			return true
		}
	}
	return false
}

func atlasImages(n *html.Node, class string) []*html.Node {
	var out []*html.Node
	eachHTMLNode(n, func(cur *html.Node) {
		if cur.Type == html.ElementNode && cur.Data == "img" && (class == "" || atlasHasClass(cur, class)) {
			out = append(out, cur)
		}
	})
	return out
}

func assertSameOriginImages(t *testing.T, root *html.Node, page string) {
	t.Helper()
	for _, img := range atlasImages(root, "") {
		src := htmlAttr(img, "src")
		if !strings.HasPrefix(src, "/") || strings.HasPrefix(src, "//") || strings.Contains(src, "://") {
			t.Errorf("%s image src %q is not a same-origin asset", page, src)
		}
	}
}

// TestAtlasBoardSurfacesShowFlagsAndFavicons is the regression guard for #112.
// The flags and favicons existed and were served, but the board groups, the
// collapsed up rows, the worst list, and the treemap did not show them. This
// checks the Atlas surfaces Greg looks at, including the code-only fallback
// when a country has no flag artwork.
func TestAtlasBoardSurfacesShowFlagsAndFavicons(t *testing.T) {
	t.Parallel()

	m := atlasBoardFleet()
	root := atlasHTML(t, "/", m)

	groups := atlasNodes(root, "atlas-group")
	if len(groups) == 0 {
		t.Fatal("atlas rendered no board group rows")
	}
	for _, group := range groups {
		if len(atlasImages(group, "favicon-inline")) == 0 {
			t.Errorf("board group %q has no member favicon", htmlAttr(group, "data-atlas-sector"))
		}
	}

	sectors := atlasNodes(root, "sector")
	if len(sectors) == 0 {
		t.Fatal("atlas rendered no board sectors")
	}
	for _, sector := range sectors {
		if len(atlasImages(sector, "favicon-inline")) == 0 {
			t.Errorf("sector %q has no favicon in its summary, so a collapsed up group is bare",
				htmlAttr(sector, "data-sector"))
		}
	}

	tiles := atlasNodes(root, "tile")
	if len(tiles) == 0 {
		t.Fatal("atlas rendered no board tiles")
	}
	for _, tile := range tiles {
		if len(atlasImages(tile, "favicon")) == 0 {
			t.Errorf("tile %q has no favicon", htmlAttr(tile, "data-target"))
		}
		switch htmlAttr(tile, "data-target") {
		case "de.example":
			if len(atlasImages(tile, "flag")) == 0 {
				t.Error("the DE tile has no flag")
			}
		case "xn.example":
			missing := atlasDescendants(tile, "flag-missing")
			if len(missing) != 1 || nodeText(missing[0]) != "XN" {
				t.Error("the XN tile does not fall back to the country code")
			}
			if len(atlasImages(tile, "flag")) != 0 {
				t.Error("the XN tile requested a flag image that does not exist")
			}
		}
	}

	mapTiles := atlasNodes(root, "map-tile")
	if len(mapTiles) == 0 {
		t.Fatal("atlas rendered no treemap tiles")
	}
	mapIcons := 0
	for _, tile := range mapTiles {
		mapIcons += len(atlasImages(tile, "favicon-inline"))
	}
	if mapIcons == 0 {
		t.Error("no treemap tile shows a favicon")
	}

	worst := atlasNodes(root, "atlas-worst-row")
	if len(worst) == 0 {
		t.Fatal("atlas rendered no worst-now rows")
	}
	for _, row := range worst {
		if len(atlasImages(row, "favicon-inline")) != 0 {
			t.Error("a worst-now row still carries a generated favicon")
		}
		if len(atlasImages(row, "flag")) == 0 {
			t.Error("a worst-now row has no flag")
		}
	}

	assertSameOriginImages(t, root, "atlas")

	// The country lens adds group flags without dropping the member favicons.
	countryRoot := atlasHTML(t, "/?group=country", m)
	countryGroups := atlasNodes(countryRoot, "atlas-group")
	if len(countryGroups) == 0 {
		t.Fatal("country grouping rendered no board group rows")
	}
	sawDE, sawXN := false, false
	for _, group := range countryGroups {
		if len(atlasImages(group, "favicon-inline")) == 0 {
			t.Errorf("country group %q has no member favicon", htmlAttr(group, "data-atlas-sector"))
		}
		switch htmlAttr(group, "data-atlas-sector") {
		case "DE":
			sawDE = true
			if len(atlasImages(group, "flag")) == 0 {
				t.Error("the DE country group has no flag")
			}
		case "XN":
			sawXN = true
			if len(atlasImages(group, "flag")) != 0 {
				t.Error("the XN country group requested a flag image that does not exist")
			}
			missing := atlasDescendants(group, "flag-missing")
			if len(missing) != 1 || nodeText(missing[0]) != "XN" {
				t.Error("the XN country group does not fall back to the country code")
			}
		}
	}
	if !sawDE || !sawXN {
		t.Fatalf("country grouping missing DE or XN bucket (DE=%v XN=%v)", sawDE, sawXN)
	}
	for _, missing := range atlasNodes(countryRoot, "flag-missing") {
		if nodeText(missing) != "XN" {
			t.Errorf("unexpected flag fallback %q", nodeText(missing))
		}
	}
	assertSameOriginImages(t, countryRoot, "atlas country grouping")
}
