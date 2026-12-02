package web_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

func lastUpFleet(now time.Time) *board.Memory {
	return board.NewMemory(
		board.Target{
			ID: "d1", Name: "Down Known", Host: "known.example", Sector: "airline",
			State: board.StateDown, Since: now.Add(-3 * time.Hour),
			LastUp: now.Add(-3*time.Hour - 12*time.Minute),
		},
		board.Target{
			ID: "d2", Name: "Down Unknown", Host: "unknown.example", Sector: "airline",
			State: board.StateDown, Since: now.Add(-90 * time.Minute),
		},
		board.Target{
			ID: "u1", Name: "Up", Host: "up.example", Sector: "airline",
			State: board.StateUp, LastUp: now.Add(-time.Minute),
		},
		board.Target{
			ID: "g1", Name: "Degraded", Host: "degraded.example", Sector: "airline",
			State: board.StateDegraded, LastUp: now.Add(-time.Hour),
		},
	)
}

func getPage(t *testing.T, path string, m *board.Memory) string {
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

func TestDownTilesShowLastSeenUp(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	page := getPage(t, "/", lastUpFleet(now))

	if got := strings.Count(page, `data-testid="last-up"`); got != 2 {
		t.Fatalf("last up lines = %d, want 2 (only the two down tiles)", got)
	}
	if !strings.Contains(page, "last seen up <time") {
		t.Error("the known last up time is missing")
	}
	if !strings.Contains(page, `3h 12m</time> ago`) {
		t.Errorf("want a 3h 12m age (give or take the render second) in:\n%s", page)
	}
	wantISO := now.Add(-3*time.Hour - 12*time.Minute).Format(time.RFC3339)
	if !strings.Contains(page, `datetime="`+wantISO+`"`) {
		t.Errorf("machine readable time %q missing", wantISO)
	}
	if !strings.Contains(page, `title="`+now.Add(-3*time.Hour-12*time.Minute).Format("2006-01-02 15:04:05 MST")+`"`) {
		t.Error("absolute time is missing from the title")
	}
	// Honest about a missing observation.
	if !strings.Contains(page, "no up observation on record") {
		t.Error("an unknown last up must say so")
	}
	// The timer carries its age so the script ticks without a server call.
	if !strings.Contains(page, `data-age-ms="`) {
		t.Error("data-age-ms missing")
	}
	// An up or degraded tile never shows the line.
	for _, id := range []string{"up.example", "degraded.example"} {
		i := strings.Index(page, `data-target="`+id+`"`)
		j := strings.Index(page[i:], "</a>")
		if strings.Contains(page[i:i+j], "last seen up") {
			t.Errorf("%s shows a last seen up line", id)
		}
	}
	// Screen readers get the same fact through the tile's label.
	if !strings.Contains(page, "last seen up 3h 12m ago") {
		t.Error("the tile aria-label does not carry the last up age")
	}
	// No live region around the ticking text.
	if strings.Contains(page, `class="last-up" data-testid="last-up" aria-live`) {
		t.Error("the timer must not be a live region")
	}
}

func TestGroupHeaderShowsLongestDown(t *testing.T) {
	t.Parallel()

	page := getPage(t, "/", lastUpFleet(time.Now().UTC()))
	if !strings.Contains(page, `data-testid="sector-longest-down">longest down <time class="age"`) {
		t.Fatalf("group header has no longest down:\n%s", page)
	}
	if !strings.Contains(page, "3h 0m</time>") {
		t.Error("longest down should be the oldest down tile (3h)")
	}
}

func TestTargetDetailShowsLastSeenUp(t *testing.T) {
	t.Parallel()

	page := getPage(t, "/targets/d1", lastUpFleet(time.Now().UTC()))
	if !strings.Contains(page, `data-testid="last-up"`) || !strings.Contains(page, "3h 12m") {
		t.Fatalf("target detail has no last seen up:\n%s", page)
	}
	if !strings.Contains(page, `<script src="/static/age.js" defer></script>`) {
		t.Error("the ticking script is missing from the detail page")
	}
	up := getPage(t, "/targets/u1", lastUpFleet(time.Now().UTC()))
	if strings.Contains(up, `data-testid="last-up"`) {
		t.Error("an up target must not show a last seen up line")
	}
}

func TestIncidentTargetsShowLastSeenUpWhileDown(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	history := &fakeIncidentHistory{
		items: []store.Incident{{
			ID: "inc-1", OpenedAt: now.Add(-time.Hour), Scope: "sector", ScopeValue: "airline",
			Headline: "airline failing", Confidence: "high",
		}},
		targets: []string{"d1", "u1", "missing"},
	}
	ts := newServerWithIncidents(t, testToken, lastUpFleet(now), history)
	client, _ := newClient(t)
	login(t, ts, client, testToken)
	resp, err := client.Get(ts.URL + "/incidents/inc-1") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, `data-testid="last-up"`); got != 1 {
		t.Fatalf("incident last up lines = %d, want 1 (only the down target):\n%s", got, page)
	}
	if !strings.Contains(page, "Down Known (known.example)") || !strings.Contains(page, "missing") {
		t.Error("incident targets are not labelled")
	}
}
