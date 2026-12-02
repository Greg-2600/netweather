package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

func upCollapseFleet(up int, down int) *board.Memory {
	targets := make([]board.Target, 0, up+down)
	for i := 0; i < up; i++ {
		targets = append(targets, board.Target{
			ID: fmt.Sprintf("u%d", i), Name: fmt.Sprintf("Up %d", i), Host: fmt.Sprintf("up%d.example", i),
			Sector: "cloud", State: board.StateUp,
		})
	}
	for i := 0; i < down; i++ {
		targets = append(targets, board.Target{
			ID: fmt.Sprintf("d%d", i), Name: fmt.Sprintf("Down %d", i), Host: fmt.Sprintf("down%d.example", i),
			Sector: "cloud", State: board.StateDown,
		})
	}
	return board.NewMemory(targets...)
}

func boardPage(t *testing.T, m *board.Memory) string {
	t.Helper()

	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	return body(t, resp)
}

func TestLargeUpGroupWithProblemsCollapsesUpTiles(t *testing.T) {
	t.Parallel()

	page := boardPage(t, upCollapseFleet(8, 2))

	if !strings.Contains(page, `data-testid="up-collapse"`) {
		t.Fatalf("up tiles were not collapsed:\n%s", page)
	}
	if !strings.Contains(page, `<span class="up-collapse-text">8 up</span>`) {
		t.Error("collapse summary does not state the up count")
	}
	if !strings.Contains(page, `data-testid="sector-up">8 up</span>`) {
		t.Error("group header does not state the up count")
	}
	// The group has problems, so it stays open by default.
	if !strings.Contains(page, `data-testid="sector" data-sector="cloud" open`) {
		t.Error("group with problems must default open")
	}
	// Down tiles come before the collapsed up collection, so they stay visible.
	collapse := strings.Index(page, `data-testid="up-collapse"`)
	for i := 0; i < 2; i++ {
		down := strings.Index(page, fmt.Sprintf(`data-target="down%d.example"`, i))
		if down < 0 || down > collapse {
			t.Errorf("down tile %d is not visible before the up collection (down=%d collapse=%d)", i, down, collapse)
		}
	}
	// Every up tile is inside the collection, none before it.
	for i := 0; i < 8; i++ {
		up := strings.Index(page, fmt.Sprintf(`data-target="up%d.example"`, i))
		if up < collapse {
			t.Errorf("up tile %d is outside the collection", i)
		}
	}
	// The disclosure is a native details element and is closed by default.
	if strings.Contains(page, `class="up-collapse" data-testid="up-collapse" open`) {
		t.Error("up collection must start closed")
	}
}

func TestSmallUpGroupIsNotCollapsed(t *testing.T) {
	t.Parallel()

	// Exactly the threshold: not "more than 5".
	page := boardPage(t, upCollapseFleet(5, 1))
	if strings.Contains(page, `data-testid="up-collapse"`) {
		t.Fatal("a group with 5 up targets must not collapse them")
	}
	if !strings.Contains(page, `data-target="up4.example"`) {
		t.Error("up tile missing")
	}
}

func TestHealthyGroupHeaderShowsUpCountAndIsClosed(t *testing.T) {
	t.Parallel()

	page := boardPage(t, upCollapseFleet(9, 0))
	if strings.Contains(page, `data-testid="up-collapse"`) {
		t.Error("an all up group is already collapsed as a whole; no nested collection")
	}
	if !strings.Contains(page, `data-testid="sector-up">9 up</span>`) {
		t.Error("collapsed header does not show the up count")
	}
	if strings.Contains(page, `data-testid="sector" data-sector="cloud" open`) {
		t.Error("healthy group must start closed")
	}
}

func countryFleet(up int, down int) *board.Memory {
	targets := make([]board.Target, 0, up+down)
	codes := []string{"AA", "AB", "AC", "AD", "AE", "AF", "AG", "AH", "AI", "AJ"}
	for i := 0; i < up; i++ {
		targets = append(targets, board.Target{
			ID: fmt.Sprintf("cu%d", i), Name: "U", Host: fmt.Sprintf("cu%d.example", i),
			Sector: "cloud", State: board.StateUp, Country: codes[i],
		})
	}
	for i := 0; i < down; i++ {
		targets = append(targets, board.Target{
			ID: fmt.Sprintf("cd%d", i), Name: "D", Host: fmt.Sprintf("cd%d.example", i),
			Sector: "cloud", State: board.StateDown, Country: fmt.Sprintf("Z%c", 'A'+i),
		})
	}
	return board.NewMemory(targets...)
}

func TestWorldPagesCollapseManyUpCountries(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, countryFleet(8, 1))
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	for _, path := range []string{"/atlas", "/world"} {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		if !strings.Contains(page, `data-testid="up-collapse-countries"`) {
			t.Fatalf("%s: up countries were not collapsed", path)
		}
		if !strings.Contains(page, "8 countries up") {
			t.Errorf("%s: summary does not state the up country count", path)
		}
		collapse := strings.Index(page, `data-testid="up-collapse-countries"`)
		down := strings.Index(page, `data-country="ZA"`)
		if down < 0 || down > collapse {
			t.Errorf("%s: the down country must stay visible before the collection", path)
		}
		if up := strings.Index(page, `data-country="AA"`); up < collapse {
			t.Errorf("%s: an up country is outside the collection", path)
		}
	}
}

func TestWorldPageKeepsFewUpCountriesInline(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, countryFleet(3, 1))
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, resp); strings.Contains(page, `data-testid="up-collapse-countries"`) {
		t.Fatal("3 up countries must stay inline")
	}
}
