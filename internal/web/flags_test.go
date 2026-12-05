package web_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

func flagFleet() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "f1", Name: "German", Host: "de.example", Sector: "gov", Country: "DE", State: board.StateUp},
		board.Target{ID: "f2", Name: "Nowhere", Host: "none.example", Sector: "gov", State: board.StateUp},
		board.Target{ID: "f3", Name: "Bad", Host: "bad.example", Sector: "gov", Country: "d1", State: board.StateUp},
		board.Target{ID: "f4", Name: "Unknown", Host: "zz.example", Sector: "gov", Country: "ZZ", State: board.StateUp},
	)
}

func TestFlagRouteServesBundledSVG(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())

	for _, path := range []string{"/flag/de.svg", "/flag/DE.svg", "/flag/eu.svg", "/flag/gb.svg", "/flag/xk.svg"} {
		resp, err := http.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "image/svg+xml" {
			t.Errorf("%s Content-Type = %q", path, ct)
		}
		if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "public") || !strings.Contains(cc, "max-age=86400") {
			t.Errorf("%s Cache-Control = %q", path, cc)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s nosniff = %q", path, got)
		}
		if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'; style-src 'unsafe-inline'; sandbox" {
			t.Errorf("%s CSP = %q", path, got)
		}
		if !strings.Contains(page, "<svg") {
			t.Errorf("%s body is not an SVG", path)
		}
	}
}

func TestFlagRouteRejectsUnknownCodesAndPathTricks(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())

	paths := []string{
		"/flag/zz.svg",
		"/flag/../x",
		"/flag/../x.svg",
		"/flag/%2e%2e/x.svg",
		"/flag//de.svg",
		"/flag/de.png",
		"/flag/de",
		"/flag/",
	}
	for _, path := range paths {
		resp, err := http.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestTilesCarryADecorativeFlagAndTheCountryAsText(t *testing.T) {
	t.Parallel()

	page := flagGet(t, "/", flagFleet())

	const img = `<img class="flag" src="/flag/de.svg" alt="" aria-hidden="true" width="20" height="15" loading="lazy">`
	if !strings.Contains(page, img) {
		t.Errorf("tile flag missing:\n%s", page)
	}
	if got := strings.Count(page, `data-testid="tile-flag"`); got != 1 {
		t.Errorf("tile flags = %d, want 1 (no country and an invalid code get no flag)", got)
	}
	if strings.Contains(page, `src="/flag/d1.svg"`) || strings.Contains(page, `src="/flag/zz.svg"`) || strings.Contains(page, `src="/flag/.svg"`) {
		t.Error("an unknown or invalid code must not get a flag image")
	}
	if strings.Count(page, `data-testid="flag-missing"`) != 2 {
		t.Errorf("codes with no artwork should show the code and no image, count = %d", strings.Count(page, `data-testid="flag-missing"`))
	}
	if !strings.Contains(page, "German (de.example): Up, country DE") && !strings.Contains(page, ", country DE") {
		t.Error("the country must also be text in the tile label, not only a flag")
	}
	// The flag is decorative.
	if !strings.Contains(page, `class="flag" src="/flag/de.svg" alt="" aria-hidden="true"`) {
		t.Error("the flag must be aria-hidden")
	}
}

func TestCountryGroupHeadersShowFlags(t *testing.T) {
	t.Parallel()

	page := flagGet(t, "/?group=country", flagFleet())
	if !strings.Contains(page, `data-testid="sector-flag"`) || !strings.Contains(page, `src="/flag/de.svg"`) {
		t.Errorf("country group header has no flag:\n%s", page)
	}
	if got := strings.Count(page, `data-testid="sector-flag"`); got != 1 {
		t.Errorf("group flags = %d, want 1 (the unknown and invalid buckets get none)", got)
	}

	sector := flagGet(t, "/", flagFleet())
	if strings.Contains(sector, `data-testid="sector-flag"`) {
		t.Error("only the country grouping shows group flags")
	}
}

func TestTargetDetailShowsTheFlagBesideTheHost(t *testing.T) {
	t.Parallel()

	page := flagGet(t, "/targets/f1", flagFleet())
	if !strings.Contains(page, `data-testid="target-flag"`) || !strings.Contains(page, `src="/flag/de.svg"`) {
		t.Errorf("target detail flag missing:\n%s", page)
	}
	if !strings.Contains(page, `> de.example`) {
		t.Errorf("target detail flag is not followed by the host:\n%s", page)
	}
}

func flagGet(t *testing.T, path string, m *board.Memory) string {
	t.Helper()

	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)
	resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", path, resp.StatusCode)
	}
	return body(t, resp)
}
