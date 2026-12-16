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

type incidentTimelineCSVLookup struct {
	mu    sync.Mutex
	inc   store.Incident
	found bool
	err   error
	calls []string
}

func (f *incidentTimelineCSVLookup) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return []store.Incident{f.inc}, nil
}

func (f *incidentTimelineCSVLookup) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id)
	if f.err != nil {
		return store.Incident{}, nil, nil, f.err
	}
	if !f.found || id != f.inc.ID {
		return store.Incident{}, nil, nil, sql.ErrNoRows
	}
	return f.inc, nil, nil, nil
}

func (f *incidentTimelineCSVLookup) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func incidentTimelineCSVServer(t *testing.T, token string, history IncidentHistory) *httptest.Server {
	t.Helper()

	m := board.NewMemory()
	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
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

func readIncidentTimelineCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

func newIncidentTimelineFixture() *incidentTimelineCSVLookup {
	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	closed := time.Date(2026, 11, 17, 14, 30, 0, 0, time.FixedZone("CET", 2*60*60))
	annotated := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	return &incidentTimelineCSVLookup{
		found: true,
		inc: store.Incident{
			ID: "inc-open", OpenedAt: opened, ClosedAt: closed, ClosedReason: "cluster cleared",
			AnnotatedAt: annotated, Annotation: "AWS us-east-1, confirmed",
			Verdict: "INCIDENT", Scope: "sector", ScopeValue: "airline",
			Headline: "5 of 6 targets failing on sector=airline", Confidence: "high",
		},
	}
}

// TestIncidentTimelineCSV pins the export to the same opened, closed, and
// annotation milestones the incident page renders, in page order, with RFC
// 4180 encoding, UTC timestamps, and the page's link.
func TestIncidentTimelineCSV(t *testing.T) {
	t.Parallel()

	history := newIncidentTimelineFixture()
	ts := incidentTimelineCSVServer(t, historyTestToken, history)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/timeline.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="inc-open-timeline.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	if calls := history.snapshot(); len(calls) != 1 || calls[0] != "inc-open" {
		t.Fatalf("incident lookups = %v, want one lookup of inc-open", calls)
	}

	rows := readIncidentTimelineCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 milestones", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "time,state,text" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != "2026-11-17T12:00:00Z|open|Incident opened" {
		t.Fatalf("open row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != "2026-11-17T12:30:00Z|closed|Incident closed" {
		t.Fatalf("closed row = %q", got)
	}
	if got := strings.Join(rows[3], "|"); got != "2026-11-17T13:00:00Z|annotation|Operator annotation recorded" {
		t.Fatalf("annotation row = %q", got)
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
	if !strings.Contains(page, `href="/incidents/inc-open/timeline.csv"`) ||
		!strings.Contains(page, `data-testid="incident-timeline-csv"`) {
		t.Fatalf("incident page is missing the timeline CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download timeline (CSV)") {
		t.Fatal("timeline CSV link text missing")
	}
	// The page renders the same milestones in the same order the CSV exports.
	openedAt := strings.Index(page, "Incident opened")
	closedAt := strings.Index(page, "Incident closed")
	annotationAt := strings.Index(page, "Operator annotation recorded")
	if openedAt < 0 || closedAt < openedAt || annotationAt < closedAt {
		t.Fatalf("incident page timeline order changed: open=%d closed=%d annotation=%d", openedAt, closedAt, annotationAt)
	}
}

func TestIncidentTimelineCSVQuoting(t *testing.T) {
	t.Parallel()

	rows := []incidentTimelineView{
		{
			DateTime: "2026-11-17T12:00:00Z",
			State:    "annotation",
			Text:     `operator said "down, check" now`,
		},
		{
			DateTime: "2026-11-17T13:00:00Z",
			State:    "annotation",
			Text:     "line one\r\nline two",
		},
	}

	var buf bytes.Buffer
	if err := writeIncidentTimelineCSV(&buf, rows); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	if !strings.Contains(body, `"operator said ""down, check"" now"`) ||
		!strings.Contains(body, "\"line one\r\nline two\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}
	parsed := readIncidentTimelineCSV(t, body)
	if len(parsed) != 3 {
		t.Fatalf("rows = %d, want header + 2 milestones", len(parsed))
	}
	if parsed[1][2] != rows[0].Text || parsed[2][2] != "line one\nline two" {
		t.Fatalf("round-trip changed text: %q", parsed)
	}
}

func TestIncidentTimelineCSVEmpty(t *testing.T) {
	t.Parallel()

	// The writer with no milestone is the header alone.
	var buf bytes.Buffer
	if err := writeIncidentTimelineCSV(&buf, nil); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(incidentTimelineCSVHeader, ",") + "\r\n"
	if buf.String() != want {
		t.Fatalf("empty export = %q, want %q", buf.String(), want)
	}

	// An incident with only its opening milestone still links the download.
	history := newIncidentTimelineFixture()
	history.inc.ClosedAt = time.Time{}
	history.inc.AnnotatedAt = time.Time{}
	ts := incidentTimelineCSVServer(t, "", history)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/timeline.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readIncidentTimelineCSV(t, body)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want header + opening milestone", len(rows))
	}
	if got := strings.Join(rows[1], "|"); got != "2026-11-17T12:00:00Z|open|Incident opened" {
		t.Fatalf("open row = %q", got)
	}

	pageResp, page := historyGet(t, client, ts.URL+"/incidents/inc-open") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/incidents/inc-open/timeline.csv"`) {
		t.Fatalf("open-only page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestIncidentTimelineCSVUnknownIncident(t *testing.T) {
	t.Parallel()

	history := newIncidentTimelineFixture()
	ts := incidentTimelineCSVServer(t, historyTestToken, history)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/incidents/missing/timeline.csv",
		"/incidents/a/b/timeline.csv",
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
	req := httptest.NewRequest(http.MethodGet, "/incidents//timeline.csv", nil)
	(&server{deps: Deps{Incidents: history}}).handleIncidentTimelineCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such incident" {
		t.Fatalf("blank id = %d %q, want 404 no such incident", rec.Code, rec.Body.String())
	}
	if calls := history.snapshot(); len(calls) != 1 {
		t.Fatalf("blank id read incident: %v", calls)
	}
}

func TestIncidentTimelineCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	noLog := incidentTimelineCSVServer(t, "", nil)
	resp, body := historyGet(t, client, noLog.URL+"/incidents/inc-open/timeline.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident log is not configured" {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failedHistory := newIncidentTimelineFixture()
	failedHistory.err = errors.New("store: SELECT failed on /secret/netweather.db")
	failed := incidentTimelineCSVServer(t, "", failedHistory)
	resp, body = historyGet(t, client, failed.URL+"/incidents/inc-open/timeline.csv") //nolint:bodyclose // historyBody closes it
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

func TestIncidentTimelineCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	history := newIncidentTimelineFixture()

	open := incidentTimelineCSVServer(t, "", history)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/incidents/inc-open/timeline.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := incidentTimelineCSVServer(t, historyTestToken, history)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/incidents/inc-open/timeline.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/incidents/inc-open/timeline.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/incidents/inc-open/timeline.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "Incident opened") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/incidents/inc-open/timeline.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="inc-open-timeline.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestIncidentTimelineCSVFilename(t *testing.T) {
	t.Parallel()

	if got := incidentTimelineCSVFilename(`say"hi;x`); got != "say_hi_x-timeline.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := incidentTimelineCSVFilename(".."); got != "incident-timeline.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
