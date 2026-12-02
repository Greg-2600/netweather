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
	)
}

func TestTilesCarryADecorativeFlagAndTheCountryAsText(t *testing.T) {
	t.Parallel()

	page := flagGet(t, "/", flagFleet())

	// 🇩🇪 is the regional indicator pair for DE.
	if !strings.Contains(page, `data-testid="tile-flag">🇩🇪</span>`) {
		t.Errorf("tile flag missing:\n%s", page)
	}
	if got := strings.Count(page, `data-testid="tile-flag"`); got != 1 {
		t.Errorf("tile flags = %d, want 1 (no country and an invalid code get no flag)", got)
	}
	if !strings.Contains(page, "German (de.example): Up, country DE") && !strings.Contains(page, ", country DE") {
		t.Error("the country must also be text in the tile label, not only a flag")
	}
	// The flag is decorative.
	if !strings.Contains(page, `<span class="flag" aria-hidden="true" data-testid="tile-flag">`) {
		t.Error("the flag must be aria-hidden")
	}
}

func TestCountryGroupHeadersShowFlags(t *testing.T) {
	t.Parallel()

	page := flagGet(t, "/?group=country", flagFleet())
	if !strings.Contains(page, `data-testid="sector-flag">🇩🇪</span>`) {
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
	if !strings.Contains(page, `data-testid="target-flag">🇩🇪</span> de.example`) {
		t.Errorf("target detail flag missing:\n%s", page)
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
