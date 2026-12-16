package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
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

type incidentCorroborationCSVLookup struct {
	mu    sync.Mutex
	inc   store.Incident
	found bool
	err   error
	calls []string
}

func (f *incidentCorroborationCSVLookup) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return []store.Incident{f.inc}, nil
}

func (f *incidentCorroborationCSVLookup) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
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

func (f *incidentCorroborationCSVLookup) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type recordedIncidentCorroborationCall struct {
	incident string
	limit    int
}

type recordingIncidentCorroboration struct {
	mu     sync.Mutex
	events []store.ExternalEvent
	err    error
	calls  []recordedIncidentCorroborationCall
}

func (f *recordingIncidentCorroboration) Corroboration(_ context.Context, inc store.Incident, _ time.Time, limit int) ([]store.ExternalEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedIncidentCorroborationCall{incident: inc.ID, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func (f *recordingIncidentCorroboration) snapshot() []recordedIncidentCorroborationCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedIncidentCorroborationCall(nil), f.calls...)
}

func incidentCorroborationCSVServer(t *testing.T, token string, history IncidentHistory, corr Corroboration) *httptest.Server {
	t.Helper()

	m := board.NewMemory()
	deps := Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Incidents:     history,
		Corroboration: corr,
		Token:         token,
		Version:       "test",
		StartedAt:     time.Now(),
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readIncidentCorroborationCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

func newIncidentCorroborationFixture() (*incidentCorroborationCSVLookup, *recordingIncidentCorroboration) {
	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	history := &incidentCorroborationCSVLookup{
		found: true,
		inc: store.Incident{
			ID: "inc-open", OpenedAt: opened, Verdict: "INCIDENT",
			Scope: "sector", ScopeValue: "airline",
			Headline: "5 of 6 targets failing on sector=airline", Confidence: "high",
		},
	}
	corr := &recordingIncidentCorroboration{}
	return history, corr
}

// TestIncidentCorroborationCSV pins the export to the same up-to-20 feed
// events the incident page reads from Corroboration, in the reader's order,
// with RFC 4180 encoding and the page's link beside the table.
func TestIncidentCorroborationCSV(t *testing.T) {
	t.Parallel()

	history, corr := newIncidentCorroborationFixture()
	zone := time.FixedZone("CET", 2*60*60)
	// Deliberately not sorted by severity or time so the export proves it keeps
	// the reader's order instead of inventing a second ordering.
	corr.events = []store.ExternalEvent{
		{
			Feed: "unknown, \"feed\"", Kind: "note", Severity: 0.25,
			StartedAt: time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage", Severity: 1, Country: `IR, "x"`,
			StartedAt: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		},
		{
			Feed: "ris-live", Kind: "bgp_withdrawal, \"seen\"\nnext", Severity: 0.9, ASN: 7018,
			StartedAt: time.Date(2026, 11, 17, 12, 30, 0, 0, zone),
		},
	}
	ts := incidentCorroborationCSVServer(t, historyTestToken, history, corr)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="inc-open-corroboration.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if calls := history.snapshot(); len(calls) != 1 || calls[0] != "inc-open" {
		t.Fatalf("incident lookups = %v, want one lookup of inc-open", calls)
	}
	if calls := corr.snapshot(); len(calls) != 1 ||
		calls[0] != (recordedIncidentCorroborationCall{incident: "inc-open", limit: incidentCorroborationLimit}) {
		t.Fatalf("corroboration reads = %+v, want one read of inc-open with the page cap", calls)
	}

	if !strings.Contains(body, `"unknown, ""feed"""`) ||
		!strings.Contains(body, `"IR, ""x"""`) ||
		!strings.Contains(body, `"bgp_withdrawal, ""seen""`+"\r\n"+`next"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readIncidentCorroborationCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 events", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "feed,evidence,kind,place,severity,started_at,ended_at" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != `unknown, "feed"|external corroboration|note|-|0.25|2026-11-17T11:30:00Z|` {
		t.Fatalf("first row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != `statuspage|provider-reported|outage|IR, "x"|1|2026-11-17T11:00:00Z|2026-11-17T12:00:00Z` {
		t.Fatalf("second row = %q", got)
	}
	if got := strings.Join(rows[3], "|"); got != "ris-live|IP-routing corroboration|bgp_withdrawal, \"seen\"\nnext|AS7018|0.9|2026-11-17T10:30:00Z|" {
		t.Fatalf("third row = %q", got)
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
	if !strings.Contains(page, `href="/incidents/inc-open/corroboration.csv"`) ||
		!strings.Contains(page, `data-testid="incident-corroboration-csv"`) {
		t.Fatalf("incident page is missing the corroboration CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download feed corroboration (CSV)") {
		t.Fatal("corroboration CSV link text missing")
	}
}

func TestIncidentCorroborationCSVCapsAtTwenty(t *testing.T) {
	t.Parallel()

	history, corr := newIncidentCorroborationFixture()
	base := time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		corr.events = append(corr.events, store.ExternalEvent{
			Feed: fmt.Sprintf("feed-%02d", i), Kind: "outage", Severity: 0.5,
			Country: "IR", StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
	}
	ts := incidentCorroborationCSVServer(t, "", history, corr)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := corr.snapshot()
	if len(calls) != 1 || calls[0] != (recordedIncidentCorroborationCall{incident: "inc-open", limit: incidentCorroborationLimit}) {
		t.Fatalf("corroboration reads = %+v, want one read capped at %d", calls, incidentCorroborationLimit)
	}
	rows := readIncidentCorroborationCSV(t, body)
	if len(rows) != incidentCorroborationLimit+1 {
		t.Fatalf("rows = %d, want header + %d capped events", len(rows), incidentCorroborationLimit)
	}
	if rows[1][0] != "feed-00" || rows[incidentCorroborationLimit][0] != "feed-19" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", rows[1][0], rows[incidentCorroborationLimit][0])
	}
}

func TestIncidentCorroborationCSVEmpty(t *testing.T) {
	t.Parallel()

	history, corr := newIncidentCorroborationFixture()
	ts := incidentCorroborationCSVServer(t, "", history, corr)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readIncidentCorroborationCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no overlapping event", len(rows))
	}
	want := strings.Join(incidentCorroborationCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	pageResp, page := historyGet(t, client, ts.URL+"/incidents/inc-open") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/incidents/inc-open/corroboration.csv"`) {
		t.Fatalf("empty corroboration page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestIncidentCorroborationCSVUnknownIncident(t *testing.T) {
	t.Parallel()

	history, corr := newIncidentCorroborationFixture()
	corr.events = []store.ExternalEvent{
		{Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "IR", StartedAt: time.Now().UTC()},
	}
	ts := incidentCorroborationCSVServer(t, historyTestToken, history, corr)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/incidents/missing/corroboration.csv",
		"/incidents/a/b/corroboration.csv",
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
	if calls := corr.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown incident read corroboration: %+v", calls)
	}
	// Only the well-formed missing id reaches IncidentByID; a path segment with
	// a slash is rejected before any store read.
	if calls := history.snapshot(); len(calls) != 1 || calls[0] != "missing" {
		t.Fatalf("incident lookups = %v, want only the well-formed missing id", calls)
	}

	// A blank id is rejected before the incident reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/incidents//corroboration.csv", nil)
	(&server{deps: Deps{Incidents: history, Corroboration: corr}}).handleIncidentCorroborationCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such incident" {
		t.Fatalf("blank id = %d %q, want 404 no such incident", rec.Code, rec.Body.String())
	}
	if calls := history.snapshot(); len(calls) != 1 {
		t.Fatalf("blank id read incident: %v", calls)
	}
	if calls := corr.snapshot(); len(calls) != 0 {
		t.Fatalf("blank id read corroboration: %+v", calls)
	}
}

func TestIncidentCorroborationCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	noLog := incidentCorroborationCSVServer(t, "", nil, &recordingIncidentCorroboration{})
	resp, body := historyGet(t, client, noLog.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident log is not configured" {
		t.Fatalf("unconfigured incident log status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured incident log response was a CSV: %v", resp.Header)
	}

	history, _ := newIncidentCorroborationFixture()
	unwired := incidentCorroborationCSVServer(t, "", history, nil)
	resp, body = historyGet(t, client, unwired.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != incidentCorroborationNotConfiguredNote {
		t.Fatalf("unconfigured corroboration status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured corroboration response was a CSV: %v", resp.Header)
	}

	failedHistory, failedCorr := newIncidentCorroborationFixture()
	failedHistory.err = errors.New("store: SELECT failed on /secret/netweather.db")
	lookupFailed := incidentCorroborationCSVServer(t, "", failedHistory, failedCorr)
	resp, body = historyGet(t, client, lookupFailed.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident unavailable" {
		t.Fatalf("lookup failure status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "SELECT") || strings.Contains(body, "secret") {
		t.Fatalf("lookup failure leaked the internal error: %q", body)
	}
	if calls := failedCorr.snapshot(); len(calls) != 0 {
		t.Fatalf("failed lookup still read corroboration: %+v", calls)
	}

	failedReadHistory, failedReadCorr := newIncidentCorroborationFixture()
	failedReadCorr.err = errors.New("feed query failed: secret token")
	failedRead := incidentCorroborationCSVServer(t, "", failedReadHistory, failedReadCorr)
	resp, body = historyGet(t, client, failedRead.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != incidentCorroborationUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "secret") || strings.Contains(body, "feed query") {
		t.Fatalf("failed read leaked the internal error: %q", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestIncidentCorroborationCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	history, corr := newIncidentCorroborationFixture()
	corr.events = []store.ExternalEvent{
		{
			Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "IR",
			StartedAt: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
		},
	}

	open := incidentCorroborationCSVServer(t, "", history, corr)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/incidents/inc-open/corroboration.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := incidentCorroborationCSVServer(t, historyTestToken, history, corr)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/incidents/inc-open/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/incidents/inc-open/corroboration.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/incidents/inc-open/corroboration.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "external corroboration") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/incidents/inc-open/corroboration.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="inc-open-corroboration.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestIncidentCorroborationCSVFilename(t *testing.T) {
	t.Parallel()

	if got := incidentCorroborationCSVFilename(`say"hi;x`); got != "say_hi_x-corroboration.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := incidentCorroborationCSVFilename(".."); got != "incident-corroboration.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
