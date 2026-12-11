package web_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
)

type fakeMaintenanceReader struct {
	rows []store.MaintenanceWindow
	err  error
}

func (f *fakeMaintenanceReader) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	return f.rows, f.err
}

func newServerWithMaintenance(t *testing.T, reader web.MaintenanceWindowReader) *httptest.Server {
	t.Helper()

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		Incidents:   incidentsFixture(),
		Maintenance: reader,
		Version:     "test",
		StartedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestIncidentsPageShowsMaintenanceWindows(t *testing.T) {
	t.Parallel()

	starts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	reader := &fakeMaintenanceReader{rows: []store.MaintenanceWindow{
		{
			ID: 1, Components: "dns, cdn=akamai", Reason: "core switch upgrade",
			StartsAt: starts, EndsAt: starts.Add(2 * time.Hour),
		},
		{
			ID: 2, Components: " banking ", Reason: "provider maintenance",
			StartsAt: starts.Add(-time.Hour), EndsAt: starts, CompletedAt: starts.Add(time.Minute),
		},
	}}
	ts := newServerWithMaintenance(t, reader)
	client, _ := newClient(t)
	resp, page := getWithAccept(t, client, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="maintenance-list"`, "Planned maintenance", "dns, cdn=akamai",
		"core switch upgrade", "provider maintenance", ">planned<", ">completed<",
		`data-testid="incident-list"`,
		`data-testid="incident-feed-link"`,
		`data-testid="maintenance-calendar-link"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("incidents page is missing %q", want)
		}
	}
	if n := strings.Count(page, `data-testid="maintenance-row"`); n != 2 {
		t.Fatalf("maintenance rows = %d, want 2", n)
	}
}

func TestAtlasShowsMaintenanceWindows(t *testing.T) {
	t.Parallel()

	starts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	reader := &fakeMaintenanceReader{rows: []store.MaintenanceWindow{{
		ID: 1, Components: "dns", Reason: "switch upgrade",
		StartsAt: starts, EndsAt: starts.Add(2 * time.Hour),
	}}}
	m := atlasFixture()
	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		Incidents:   incidentsFixture(),
		Maintenance: reader,
		Token:       testToken,
		Version:     "test",
		StartedAt:   time.Now(),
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
	if !strings.Contains(page, `data-testid="atlas-maintenance-list"`) ||
		!strings.Contains(page, "switch upgrade") ||
		!strings.Contains(page, `data-testid="atlas-maintenance-row"`) {
		t.Fatal("the Atlas page did not show the declared maintenance window")
	}
}

func TestIncidentsPageWithoutMaintenanceReaderOmitsSection(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, "", fixture(), incidentsFixture())
	client, _ := newClient(t)
	resp, page := getWithAccept(t, client, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(page, `data-testid="maintenance-list"`) {
		t.Fatal("page claims maintenance is configured when no reader is wired")
	}
}

func TestIncidentsPageMaintenanceReadFailureIsVisible(t *testing.T) {
	t.Parallel()

	ts := newServerWithMaintenance(t, &fakeMaintenanceReader{err: errors.New("db down")})
	client, _ := newClient(t)
	resp, page := getWithAccept(t, client, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "incident log unavailable") {
		t.Fatalf("read failure = %d %q, want 503", resp.StatusCode, page)
	}
}

func TestActiveMaintenanceOnBoardAndTarget(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	m := board.NewMemory(
		board.Target{ID: "2", Name: "United", Host: "united.com", Sector: "airline", Class: "service", State: board.StateDown},
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Sector: "financial/banking", State: board.StateUp},
		board.Target{ID: "3", Name: "Cloudflare", Host: "cloudflare.com", Sector: "cloud", CDN: "cloudflare", State: board.StateBlocked},
	)
	reader := &fakeMaintenanceReader{rows: []store.MaintenanceWindow{
		{ID: 1, Components: "airline, id=2", Reason: "schedule change", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		{ID: 2, Components: "airline", Reason: "next week", StartsAt: now.Add(24 * time.Hour), EndsAt: now.Add(25 * time.Hour)},
		{ID: 3, Components: "cdn=cloudflare", Reason: "already finished", StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(time.Hour), CompletedAt: now.Add(-time.Minute)},
		{ID: 4, Components: "sector=financial/banking", Reason: "core upgrade", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)},
		{ID: 5, Components: "banking", Reason: "bare banking label", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)},
		{ID: 6, Components: "class=service", Reason: "service class window", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)},
		{ID: 7, Components: "CDN=Cloudflare", Reason: "edge maintenance", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)},
	}}

	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		Maintenance: reader,
		Version:     "test",
		StartedAt:   now,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	client, _ := newClient(t)

	resp, page := getWithAccept(t, client, ts.URL+"/board", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="board-maintenance"`,
		"Declared work is context, not an outage verdict.",
		"schedule change", "core upgrade", "bare banking label",
		"service class window", "edge maintenance",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("board missing %q", want)
		}
	}
	for _, gone := range []string{"next week", "already finished"} {
		if strings.Contains(page, gone) {
			t.Errorf("board listed a window that is not active: %q", gone)
		}
	}
	if n := strings.Count(page, `data-testid="board-maintenance-row"`); n != 5 {
		t.Fatalf("active board rows = %d, want 5", n)
	}

	_, united := getWithAccept(t, client, ts.URL+"/targets/2", "") //nolint:bodyclose // body() closes it
	for _, want := range []string{"schedule change", "service class window", "not an outage verdict"} {
		if !strings.Contains(united, want) {
			t.Errorf("united page missing %q", want)
		}
	}
	for _, gone := range []string{"core upgrade", "bare banking label", "edge maintenance", "next week", "already finished"} {
		if strings.Contains(united, gone) {
			t.Errorf("united page listed %q", gone)
		}
	}

	_, chase := getWithAccept(t, client, ts.URL+"/targets/1", "") //nolint:bodyclose // body() closes it
	if !strings.Contains(chase, "core upgrade") {
		t.Fatal("chase page did not show the sector window")
	}
	if strings.Contains(chase, "bare banking label") || strings.Contains(chase, "schedule change") {
		t.Fatalf("chase page matched a token it should not:\n%s", chase)
	}

	_, cloud := getWithAccept(t, client, ts.URL+"/targets/3", "") //nolint:bodyclose // body() closes it
	if !strings.Contains(cloud, "edge maintenance") {
		t.Fatal("cloudflare page did not match CDN=Cloudflare")
	}
	if strings.Contains(cloud, "already finished") {
		t.Fatal("a completed window was shown on the target")
	}

	// The legacy board uses the same summary.
	_, legacy := getWithAccept(t, client, ts.URL+"/board", "") //nolint:bodyclose // body() closes it
	if !strings.Contains(legacy, `data-testid="board-maintenance-row"`) || strings.Contains(legacy, "next week") {
		t.Fatal("legacy board did not keep the active-window summary")
	}

	failed, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		Maintenance: &fakeMaintenanceReader{err: errors.New("db down")},
		Version:     "test",
		StartedAt:   now,
	})
	if err != nil {
		t.Fatal(err)
	}
	bad := httptest.NewServer(failed)
	t.Cleanup(bad.Close)
	resp, page = getWithAccept(t, client, bad.URL+"/board", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, `data-testid="board-maintenance-note"`) ||
		!strings.Contains(page, "temporarily unavailable") {
		t.Fatalf("board read failure = %d, want a stated note:\n%s", resp.StatusCode, page)
	}
	resp, page = getWithAccept(t, client, bad.URL+"/targets/2", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, `data-testid="target-maintenance-note"`) {
		t.Fatalf("target read failure = %d, want a stated note:\n%s", resp.StatusCode, page)
	}

	bare := newServer(t, "", m)
	resp, page = getWithAccept(t, client, bare.URL+"/board", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK || strings.Contains(page, `data-testid="board-maintenance"`) {
		t.Fatalf("unwired reader status = %d; the section must stay absent", resp.StatusCode)
	}
}
