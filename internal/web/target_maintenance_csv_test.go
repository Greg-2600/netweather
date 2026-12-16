package web //nolint:testpackage // handler tests drive the unexported route and shared filter

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordingMaintenance struct {
	mu     sync.Mutex
	rows   []store.MaintenanceWindow
	err    error
	limits []int
}

func (f *recordingMaintenance) MaintenanceWindows(_ context.Context, limit int) ([]store.MaintenanceWindow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *recordingMaintenance) calls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]int, len(f.limits))
	copy(out, f.limits)
	return out
}

func targetMaintenanceCSVFixture() *board.Memory {
	return board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Sector: "airline",
		Class: "service", CDN: "akamai", State: board.StateDown,
	})
}

func targetMaintenanceCSVServer(t *testing.T, token string, src board.Source, m MaintenanceWindowReader) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      src,
		Maintenance: m,
		Token:       token,
		Version:     "test",
		StartedAt:   time.Now(),
	}
	if mem, ok := src.(*board.Memory); ok {
		deps.Watcher = mem
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readTargetMaintenanceCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetMaintenanceCSV checks the export against the target page's read:
// active windows that match the target in reader order, RFC 3339 UTC times,
// the derived active state, RFC 4180 quoting with CRLF records, the bounded
// read, and the page link beside the section.
func TestTargetMaintenanceCSV(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := &recordingMaintenance{rows: []store.MaintenanceWindow{
		{
			ID: 9, Components: `airline, "edge"`, Reason: "core, \"switch\"\r\nupgrade",
			StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 3, Components: "cdn=akamai", Reason: "edge maintenance",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(2 * time.Hour),
		},
		{
			ID: 4, Components: "airline", Reason: "future window",
			StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour),
		},
		{
			ID: 5, Components: "airline", Reason: "completed window",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), CompletedAt: now.Add(-time.Minute),
		},
		{
			ID: 6, Components: "airline", Reason: "ended window",
			StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour),
		},
		{
			ID: 7, Components: "host=other.com", Reason: "other target",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
	}}
	ts := targetMaintenanceCSVServer(t, historyTestToken, targetMaintenanceCSVFixture(), reader)
	client := historyClient(t, true)
	// Login redirects to the board, which also reads declared windows; only
	// the export's own read is counted below.
	historyLogin(t, ts, client, historyTestToken)
	before := len(reader.calls())

	resp, body := historyGet(t, client, ts.URL+"/targets/2/maintenance.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-maintenance.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if limits := reader.calls(); len(limits) != before+1 || limits[before] != targetMaintenanceLimit {
		t.Fatalf("maintenance reads = %v, want one bounded read of %d after login", limits[before:], targetMaintenanceLimit)
	}

	if !strings.Contains(body, `"airline, ""edge"""`) ||
		!strings.Contains(body, "\"core, \"\"switch\"\"\r\nupgrade\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readTargetMaintenanceCSV(t, body)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header + 2 matching active windows\n%s", len(rows), body)
	}
	if got := strings.Join(rows[0], ","); got != "id,components,reason,starts_at,ends_at,completed_at,state" {
		t.Fatalf("header = %q", got)
	}
	if rows[1][0] != "9" || rows[1][6] != "active" || rows[1][5] != "" {
		t.Fatalf("first row = %#v", rows[1])
	}
	if rows[1][3] != now.Add(-2*time.Hour).Format(time.RFC3339) ||
		rows[1][4] != now.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("first row times = %#v", rows[1])
	}
	if rows[2][0] != "3" || rows[2][1] != "cdn=akamai" || rows[2][2] != "edge maintenance" || rows[2][6] != "active" {
		t.Fatalf("second row = %#v", rows[2])
	}

	// Re-encoding the parsed file with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	if again.String() != body {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", body)
	}

	// The page reads the same bounded list and shows the same two windows,
	// with a link to this export beside the section.
	resp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("target page = %d", resp.StatusCode)
	}
	if n := strings.Count(page, `data-testid="target-maintenance-row"`); n != 2 {
		t.Fatalf("target maintenance rows = %d, want 2", n)
	}
	for _, want := range []string{
		`href="/targets/2/maintenance.csv"`,
		`data-testid="target-maintenance-csv"`,
		"Download planned maintenance (CSV)",
		"edge maintenance",
		"core, &#34;switch&#34;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("target page is missing %q", want)
		}
	}
	for _, gone := range []string{"future window", "completed window", "ended window", "other target"} {
		if strings.Contains(page, gone) {
			t.Errorf("target page listed an unmatched or inactive window: %q", gone)
		}
	}
}

func TestTargetMaintenanceCSVEmpty(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := &recordingMaintenance{rows: []store.MaintenanceWindow{{
		ID: 1, Components: "host=other.com", Reason: "not this target",
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}}}
	ts := targetMaintenanceCSVServer(t, "", targetMaintenanceCSVFixture(), reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/maintenance.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if want := "id,components,reason,starts_at,ends_at,completed_at,state\r\n"; body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}
	if limits := reader.calls(); len(limits) != 1 || limits[0] != targetMaintenanceLimit {
		t.Fatalf("maintenance reads = %v, want one bounded read", limits)
	}

	// No matching window means the page omits the section and its link.
	resp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK || strings.Contains(page, `data-testid="target-maintenance"`) ||
		strings.Contains(page, `/targets/2/maintenance.csv`) {
		t.Fatalf("page showed an empty maintenance section or link, status %d", resp.StatusCode)
	}
}

func TestTargetMaintenanceCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := &recordingMaintenance{rows: []store.MaintenanceWindow{{
		ID: 1, Components: "airline", Reason: "active",
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}}}
	ts := targetMaintenanceCSVServer(t, "", targetMaintenanceCSVFixture(), reader)
	client := historyClient(t, true)

	cases := []string{
		"/targets/missing/maintenance.csv",
		"/targets/a/b/maintenance.csv",
		"/targets//maintenance.csv",
	}
	for _, path := range cases {
		resp, body := historyGet(t, client, ts.URL+path) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404\n%s", path, resp.StatusCode, body)
		}
		if strings.TrimSpace(body) != "no such target" {
			t.Fatalf("%s body = %q", path, body)
		}
		if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("%s wrote a CSV for a missing target: %v", path, resp.Header)
		}
	}
	if limits := reader.calls(); len(limits) != 0 {
		t.Fatalf("unknown target read maintenance: %v", limits)
	}

	// A blank id is rejected before the target lookup or reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/targets//maintenance.csv", nil)
	(&server{deps: Deps{Maintenance: reader}}).handleTargetMaintenanceCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such target" {
		t.Fatalf("blank id = %d %q, want 404 no such target", rec.Code, rec.Body.String())
	}
	if limits := reader.calls(); len(limits) != 0 {
		t.Fatalf("blank id read maintenance: %v", limits)
	}
}

func TestTargetMaintenanceCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unwired := targetMaintenanceCSVServer(t, "", targetMaintenanceCSVFixture(), nil)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/maintenance.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetMaintenanceNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := targetMaintenanceCSVServer(t, "", targetMaintenanceCSVFixture(),
		&recordingMaintenance{err: errors.New("db down")})
	resp, body = historyGet(t, client, failed.URL+"/targets/2/maintenance.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetMaintenanceUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetMaintenanceCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := func() *recordingMaintenance {
		return &recordingMaintenance{rows: []store.MaintenanceWindow{{
			ID: 1, Components: "airline", Reason: "visible maintenance",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		}}}
	}

	open := targetMaintenanceCSVServer(t, "", targetMaintenanceCSVFixture(), reader())
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/maintenance.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw := historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, body=%q", post.StatusCode, raw)
	}
	if allow := post.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow = %q, want GET, HEAD", allow)
	}

	gated := targetMaintenanceCSVServer(t, historyTestToken, targetMaintenanceCSVFixture(), reader())
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/maintenance.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/maintenance.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/maintenance.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: this is an export under the
	// target page, not a legacy HTML page that redirects to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = loggedIn.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "visible maintenance") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/maintenance.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := loggedIn.Do(headReq) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="2-maintenance.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestTargetMaintenanceCSVFilename(t *testing.T) {
	t.Parallel()

	if got := targetMaintenanceCSVFilename(`say"hi;x`); got != "say_hi_x-maintenance.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := targetMaintenanceCSVFilename(".."); got != "target-maintenance.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
