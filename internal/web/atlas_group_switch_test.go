package web_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// TestAtlasGroupSwitchUpdatesTheBoardInPlace is the regression check for #114:
// choosing a Board groups lens must not navigate away from the Atlas. The
// server keeps the controls as ordinary same-origin links for the no-JS
// fallback, and atlas.js intercepts them, swaps the board where it sits, keeps
// scroll and keyboard focus, and records the lens with replaceState.
func TestAtlasGroupSwitchUpdatesTheBoardInPlace(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	// Filters and density must survive a lens change, so exercise the hrefs
	// with every piece of view state present.
	resp, err := client.Get(ts.URL + "/?group=cdn&focus=problems&country=US&density=comfortable") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="atlas-group-toggle"`) {
		t.Fatal("atlas Group by controls are missing")
	}
	if !strings.Contains(page, `<script src="/static/atlas.js" defer></script>`) {
		t.Fatal("atlas.js is not loaded, so the no-JS links cannot be upgraded in place")
	}

	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}

	navs := map[string]*html.Node{}
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "nav" {
			return
		}
		switch htmlAttr(n, "data-testid") {
		case "atlas-group-toggle", "group-toggle":
			navs[htmlAttr(n, "data-testid")] = n
		}
	})

	groupKeys := []string{"sector", "state", "cdn", "asn", "country", "region", "stage"}
	for _, control := range []struct {
		name string
		attr string
	}{
		{name: "atlas-group-toggle", attr: "data-atlas-group"},
		{name: "group-toggle", attr: "data-group"},
	} {
		nav := navs[control.name]
		if nav == nil {
			t.Fatalf("%s control is missing", control.name)
		}
		links := map[string]*html.Node{}
		eachHTMLNode(nav, func(n *html.Node) {
			if n.Type != html.ElementNode || n.Data != "a" {
				return
			}
			if key := htmlAttr(n, control.attr); key != "" {
				if _, dup := links[key]; dup {
					t.Errorf("%s repeats the %q lens", control.name, key)
				}
				links[key] = n
			}
		})
		for _, key := range groupKeys {
			link := links[key]
			if link == nil {
				t.Errorf("%s has no %s=%q link", control.name, control.attr, key)
				continue
			}
			href := htmlAttr(link, "href")
			u, err := url.Parse(href)
			if err != nil {
				t.Errorf("%s %s href %q: %v", control.name, key, href, err)
				continue
			}
			if u.IsAbs() || u.Path != "/" {
				t.Errorf("%s %s href = %q, want a same-origin Atlas URL", control.name, key, href)
				continue
			}
			q := u.Query()
			if got := q.Get("group"); got != key {
				t.Errorf("%s %s href group = %q, want %q", control.name, key, got, key)
			}
			if got := q.Get("focus"); got != "problems" {
				t.Errorf("%s %s href dropped focus mode: %q", control.name, key, href)
			}
			if got := q.Get("country"); got != "US" {
				t.Errorf("%s %s href dropped the country filter: %q", control.name, key, href)
			}
			if got := q.Get("density"); got != "comfortable" {
				t.Errorf("%s %s href dropped the density: %q", control.name, key, href)
			}
		}
	}

	raw, err := os.ReadFile("static/atlas.js")
	if err != nil {
		t.Fatal(err)
	}
	atlasJS := string(raw)
	for _, want := range []string{
		`a[data-group], a[data-atlas-group]`,
		"ev.preventDefault()",
		"fetch(nextURL",
		`history.replaceState(null, "", nextURL)`,
		"restoreControl(focusSelector, viewportTop, scrollX, scrollY)",
		"preventScroll: true",
		"netweather:board-updated",
		`[data-testid="atlas-board"]`,
		".atlas-embedded-board",
	} {
		if !strings.Contains(atlasJS, want) {
			t.Errorf("atlas.js no longer updates the board in place: missing %q", want)
		}
	}
}
