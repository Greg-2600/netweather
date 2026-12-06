package web_test

import (
	"net/http"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// TestAtlasPinPanelHasNoDeadFullViewControl is the regression guard for #113.
//
// The pin panel used to copy each marker's data-atlas-href into an "Open the
// full view" link. Those hrefs were the old standalone pages (/hubs and
// friends), which browsers now answer with a 303 to Atlas, so the link only
// reloaded the top of the same page. The fix drops that control instead of
// leaving a button that appears to do nothing.
//
// The pin panel must keep showing the marker detail, and the one marker that
// still has a real in-page destination (a corridor label) must keep its
// fragment fallback for readers without JavaScript.
func TestAtlasPinPanelHasNoDeadFullViewControl(t *testing.T) {
	t.Parallel()

	ts := newAtlasServer(t, atlasFixture())
	client, jar := newClient(t)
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

	var pin, corridor *html.Node
	ids := make(map[string]bool)
	eachHTMLNode(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		if id := htmlAttr(n, "id"); id != "" {
			ids[id] = true
		}
		switch htmlAttr(n, "data-testid") {
		case "atlas-pin":
			pin = n
		case "atlas-map-corridor":
			corridor = n
		case "atlas-pin-link":
			t.Error("pin panel still renders the removed dead full-view link")
		}
		if htmlAttr(n, "data-atlas-href") != "" {
			t.Errorf("<%s> still carries data-atlas-href, which fed the dead link", n.Data)
		}
	})

	if pin == nil {
		t.Fatal("atlas has no pin panel")
	}
	// Nothing in the panel should promise a navigation; the panel only holds
	// server-rendered marker text and the in-place unpin button.
	eachHTMLNode(pin, func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			t.Errorf("pin panel still contains a link (href=%q)", htmlAttr(n, "href"))
		}
	})
	if text := strings.ToLower(nodeText(pin)); strings.Contains(text, "full view") {
		t.Errorf("pin panel still promises a full view: %q", text)
	}
	if !strings.Contains(page, `data-testid="atlas-unpin"`) {
		t.Error("pin panel lost its in-place unpin control")
	}

	// The corridor marker is the one marker whose old target already existed
	// in the page, so its no-JS fragment fallback must keep working.
	if corridor == nil {
		t.Fatal("atlas has no corridor marker")
	}
	if href := htmlAttr(corridor, "href"); href != "#atlas-corridors" {
		t.Errorf("corridor marker href = %q, want #atlas-corridors", href)
	}
	if !ids["atlas-corridors"] {
		t.Error("corridor marker points at #atlas-corridors, but that id is missing")
	}

	// The old hub "full view" destination is not a separate page any more:
	// a browser request is redirected to Atlas, which is why the pin panel did
	// nothing useful. Keep that behaviour explicit so a future re-add of the
	// link is recognised as a regression.
	anon := noRedirectClient(jar)
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/hubs", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	redirect, err := anon.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, redirect)
	if redirect.StatusCode != http.StatusSeeOther || redirect.Header.Get("Location") != "/" {
		t.Errorf("browser /hubs = %d %q, want 303 /", redirect.StatusCode, redirect.Header.Get("Location"))
	}
}
