package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
	"database/sql"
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

type incidentTargetsCSVLookup struct {
	mu      sync.Mutex
	inc     store.Incident
	targets []string
	found   bool
	err     error
	calls   []string
}

func (f *incidentTargetsCSVLookup) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return []store.Incident{f.inc}, nil
}

func (f *incidentTargetsCSVLookup) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id)
	if f.err != nil {
		return store.Incident{}, nil, nil, f.err
	}
	if !f.found || id != f.inc.ID {
		return store.Incident{}, nil, nil, sql.ErrNoRows
	}
	return f.inc, nil, append([]string(nil), f.targets...), nil
}

func (f *incidentTargetsCSVLookup) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func incidentTargetsCSVServer(t *testing.T, token string, src board.Source, history IncidentHistory) *httptest.Server {
	t.Helper()

	if src == nil {
		src = board.NewMemory()
	}
	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Watcher:   board.NewMemory(),
		Incidents: history,
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readIncidentTargetsCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

func newIncidentTargetsFixture() *incidentTargetsCSVLookup {
	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	return &incidentTargetsCSVLookup{
		found: true,
		inc: store.Incident{
			ID: "inc-open", OpenedAt: opened, Verdict: "INCIDENT",
			Scope: "sector", ScopeValue: "airline",
			Headline: "5 of 6 targets failing on sector=airline", Confidence: "high",
		},
	}
}

// TestIncidentTargetsCSV pins the export to the affected targets the incident
// page lists, in the reader's order, with the page's point-lookup labels, RFC
// 4180 encoding, the last-up timer instant, and the page's link.
func TestIncidentTargetsCSV(t *testing.T) {
	t.Parallel()

	lastUp := time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC)
	src := board.NewMemory(
		board.Target{
			ID: "t-down", Name: `Airlines, "Intl"`, Host: "air.example",
			State: board.StateDown, LastUp: lastUp,
		},
		board.Target{
			ID: "t-up", Name: "Cloud", Host: "cloud.example",
			State: board.StateUp, LastUp: lastUp.Add(time.Hour),
		},
	)
	history := newIncidentTargetsFixture()
	history.targets = []string{"t-down", "missing", "t-up"}
	ts := incidentTargetsCSVServer(t, historyTestToken, src, history)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/targets.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="inc-open-targets.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if calls := history.snapshot(); len(calls) != 1 || calls[0] != "inc-open" {
		t.Fatalf("incident lookups = %v, want one lookup of inc-open", calls)
	}
	if !strings.Contains(body, `"Airlines, ""Intl"" (air.example)"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readIncidentTargetsCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 targets", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "id,label,last_up" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != `t-down|Airlines, "Intl" (air.example)|2026-11-17T11:00:00Z` {
		t.Fatalf("first row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != "missing|missing|" {
		t.Fatalf("unknown-target row = %q", got)
	}
	if got := strings.Join(rows[3], "|"); got != "t-up|Cloud (cloud.example)|" {
		t.Fatalf("up-target row = %q", got)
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

	pageResp, page := historyGet(t, client, ts.URL+"/incidents/inc-open") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("incident page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `href="/incidents/inc-open/targets.csv"`) ||
		!strings.Contains(page, `data-testid="incident-targets-csv"`) {
		t.Fatalf("incident page is missing the affected-targets CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download affected targets (CSV)") {
		t.Fatal("affected-targets CSV link text missing")
	}
}

func TestIncidentTargetsCSVEmpty(t *testing.T) {
	t.Parallel()

	history := newIncidentTargetsFixture()
	ts := incidentTargetsCSVServer(t, "", nil, history)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/targets.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readIncidentTargetsCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no affected targets", len(rows))
	}
	want := strings.Join(incidentTargetsCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	pageResp, page := historyGet(t, client, ts.URL+"/incidents/inc-open") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/incidents/inc-open/targets.csv"`) {
		t.Fatalf("empty affected-targets page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestIncidentTargetsCSVUnknownIncident(t *testing.T) {
	t.Parallel()

	history := newIncidentTargetsFixture()
	history.targets = []string{"t-down"}
	ts := incidentTargetsCSVServer(t, historyTestToken, nil, history)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/incidents/missing/targets.csv",
		"/incidents/a/b/targets.csv",
	}
	for _, path := range cases {
		resp, body := historyGet(t, client, ts.URL+path) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404\n%s", path, resp.StatusCode, body)
		}
		if strings.TrimSpace(body) != "no such incident" {
			t.Fatalf("%s body = %q", path, body)
		}
		if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("%s wrote a CSV for a missing incident: %v", path, resp.Header)
		}
	}
	// Only the well-formed missing id reaches IncidentByID; a path segment with
	// a slash is rejected before any store read.
	if calls := history.snapshot(); len(calls) != 1 || calls[0] != "missing" {
		t.Fatalf("incident lookups = %v, want only the well-formed missing id", calls)
	}

	// A blank id is rejected before the incident reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/incidents//targets.csv", nil)
	(&server{deps: Deps{Incidents: history}}).handleIncidentTargetsCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such incident" {
		t.Fatalf("blank id = %d %q, want 404 no such incident", rec.Code, rec.Body.String())
	}
	if calls := history.snapshot(); len(calls) != 1 {
		t.Fatalf("blank id read incident: %v", calls)
	}
}

func TestIncidentTargetsCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	noLog := incidentTargetsCSVServer(t, "", nil, nil)
	resp, body := historyGet(t, client, noLog.URL+"/incidents/inc-open/targets.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident log is not configured" {
		t.Fatalf("unconfigured incident log status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failedHistory := newIncidentTargetsFixture()
	failedHistory.err = errors.New("store: SELECT failed on /secret/netweather.db")
	failed := incidentTargetsCSVServer(t, "", nil, failedHistory)
	resp, body = historyGet(t, client, failed.URL+"/incidents/inc-open/targets.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident unavailable" {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "SELECT") || strings.Contains(body, "secret") {
		t.Fatalf("failed read leaked the internal error: %q", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestIncidentTargetsCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	history := newIncidentTargetsFixture()
	history.targets = []string{"t-down"}
	src := board.NewMemory(board.Target{
		ID: "t-down", Name: "Airlines", Host: "air.example",
		State: board.StateDown, LastUp: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
	})

	open := incidentTargetsCSVServer(t, "", src, history)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/incidents/inc-open/targets.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := incidentTargetsCSVServer(t, historyTestToken, src, history)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/incidents/inc-open/targets.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/incidents/inc-open/targets.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/incidents/inc-open/targets.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: this is an export under the
	// incident page, not a legacy HTML page that redirects to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = loggedIn.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "air.example") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/incidents/inc-open/targets.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="inc-open-targets.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestIncidentTargetsCSVFilename(t *testing.T) {
	t.Parallel()

	if got := incidentTargetsCSVFilename(`say"hi;x`); got != "say_hi_x-targets.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := incidentTargetsCSVFilename(".."); got != "incident-targets.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
