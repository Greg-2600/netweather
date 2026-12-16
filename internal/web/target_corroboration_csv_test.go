package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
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

type recordedTargetCorroborationCall struct {
	country string
	asn     int
	since   time.Time
	limit   int
}

type recordingTargetCorroboration struct {
	mu     sync.Mutex
	events []store.ExternalEvent
	err    error
	calls  []recordedTargetCorroborationCall
}

func (f *recordingTargetCorroboration) ScopeCorroboration(_ context.Context, country string, asn int, since time.Time, limit int) ([]store.ExternalEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedTargetCorroborationCall{
		country: country, asn: asn, since: since, limit: limit,
	})
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func (f *recordingTargetCorroboration) snapshot() []recordedTargetCorroborationCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedTargetCorroborationCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func targetCorroborationCSVFixture() *board.Memory {
	return board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Country: "US", ASN: 62041,
		State: board.StateDown, Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
	})
}

func targetCorroborationCSVServer(t *testing.T, token string, src board.Source, corr TargetCorroboration) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:              src,
		TargetCorroboration: corr,
		Vantage:             "local",
		Token:               token,
		Version:             "test",
		StartedAt:           time.Now(),
	}
	if m, ok := src.(*board.Memory); ok {
		deps.Watcher = m
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readTargetCorroborationCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetCorroborationCSV checks the export against the target page's read:
// reader order, the target's own country and ASN, the shared 24-hour window
// and 10-event cap, stored numeric severity, UTC RFC 3339 timestamps, RFC 4180
// quoting with CRLF records, and the page link beside the table.
func TestTargetCorroborationCSV(t *testing.T) {
	t.Parallel()

	corr := &recordingTargetCorroboration{events: []store.ExternalEvent{
		{
			Feed: "unknown, \"feed\"", Kind: "note", Severity: 0.25,
			StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage", Severity: 1, Country: `US, "x"`,
			StartedAt: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		},
		{
			Feed: "ris-live", Kind: "bgp_withdrawal, \"seen\"\nnext", Severity: 0.9, ASN: 7018,
			StartedAt: time.Date(2026, 12, 15, 12, 30, 0, 0, time.FixedZone("CET", 2*60*60)),
		},
	}}
	ts := targetCorroborationCSVServer(t, historyTestToken, targetCorroborationCSVFixture(), corr)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	before := time.Now().UTC()
	resp, body := historyGet(t, client, ts.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	after := time.Now().UTC()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-corroboration.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := corr.snapshot()
	if len(calls) != 1 {
		t.Fatalf("corroboration reads = %d, want one bounded read", len(calls))
	}
	call := calls[0]
	if call.country != "US" || call.asn != 62041 || call.limit != targetCorroborationLimit {
		t.Fatalf("corroboration call = %+v, want target scope with the page cap", call)
	}
	wantSince := before.Add(-targetCorroborationWindow)
	if call.since.Before(wantSince.Add(-time.Second)) || call.since.After(after.Add(-targetCorroborationWindow).Add(time.Second)) {
		t.Fatalf("corroboration since = %s, want about %s", call.since, wantSince)
	}

	if !strings.Contains(body, `"unknown, ""feed"""`) ||
		!strings.Contains(body, `"US, ""x"""`) ||
		!strings.Contains(body, `"bgp_withdrawal, ""seen""`+"\r\n"+`next"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readTargetCorroborationCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 events", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "feed,evidence,kind,place,severity,started_at,ended_at" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != `unknown, "feed"|external corroboration|note|-|0.25|2026-12-15T11:30:00Z|` {
		t.Fatalf("first row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != `statuspage|provider-reported|outage|US, "x"|1|2026-12-15T11:00:00Z|2026-12-15T12:00:00Z` {
		t.Fatalf("second row = %q", got)
	}
	if got := strings.Join(rows[3], "|"); got != "ris-live|IP-routing corroboration|bgp_withdrawal, \"seen\"\nnext|AS7018|0.9|2026-12-15T10:30:00Z|" {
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

	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("target page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `href="/targets/2/corroboration.csv"`) ||
		!strings.Contains(page, `data-testid="target-corroboration-csv"`) {
		t.Fatalf("target page is missing the corroboration CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download feed corroboration (CSV)") {
		t.Fatal("corroboration CSV link text missing")
	}
}

func TestTargetCorroborationCSVCapsAtTen(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC)
	var many []store.ExternalEvent
	for i := 0; i < 25; i++ {
		many = append(many, store.ExternalEvent{
			Feed: fmt.Sprintf("feed-%02d", i), Kind: "outage", Severity: 0.5,
			Country: "US", StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
	}
	corr := &recordingTargetCorroboration{events: many}
	ts := targetCorroborationCSVServer(t, "", targetCorroborationCSVFixture(), corr)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := corr.snapshot()
	if len(calls) != 1 || calls[0].limit != targetCorroborationLimit {
		t.Fatalf("corroboration calls = %+v, want one read capped at %d", calls, targetCorroborationLimit)
	}
	rows := readTargetCorroborationCSV(t, body)
	if len(rows) != targetCorroborationLimit+1 {
		t.Fatalf("rows = %d, want header + %d capped events", len(rows), targetCorroborationLimit)
	}
	if rows[1][0] != "feed-00" || rows[targetCorroborationLimit][0] != "feed-09" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", rows[1][0], rows[targetCorroborationLimit][0])
	}
}

func TestTargetCorroborationCSVEmpty(t *testing.T) {
	t.Parallel()

	corr := &recordingTargetCorroboration{}
	ts := targetCorroborationCSVServer(t, "", targetCorroborationCSVFixture(), corr)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readTargetCorroborationCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no events", len(rows))
	}
	want := strings.Join(targetCorroborationCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	// The page still links the file when there are no events, so an operator
	// can download the empty evidence explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/corroboration.csv"`) {
		t.Fatalf("empty corroboration page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetCorroborationCSVNoScope(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com",
		State: board.StateDown, Port: 443, Probe: "http", Tier: 2, IntervalS: 300,
	})
	corr := &recordingTargetCorroboration{events: []store.ExternalEvent{{
		Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
	}}}
	ts := targetCorroborationCSVServer(t, "", m, corr)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if got := strings.TrimSpace(body); got != strings.Join(targetCorroborationCSVHeader, ",") {
		t.Fatalf("no-scope export = %q, want the header alone", body)
	}
	if calls := corr.snapshot(); len(calls) != 0 {
		t.Fatalf("no-scope target read corroboration: %+v", calls)
	}
}

func TestTargetCorroborationCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	corr := &recordingTargetCorroboration{events: []store.ExternalEvent{{
		Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Now().UTC(),
	}}}
	ts := targetCorroborationCSVServer(t, historyTestToken, targetCorroborationCSVFixture(), corr)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/corroboration.csv",
		"/targets/a/b/corroboration.csv",
		"/targets//corroboration.csv",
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
	if calls := corr.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read corroboration: %+v", calls)
	}

	// A blank id is rejected before the target lookup or reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/targets//corroboration.csv", nil)
	(&server{deps: Deps{TargetCorroboration: corr}}).handleTargetCorroborationCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such target" {
		t.Fatalf("blank id = %d %q, want 404 no such target", rec.Code, rec.Body.String())
	}
	if calls := corr.snapshot(); len(calls) != 0 {
		t.Fatalf("blank id read corroboration: %+v", calls)
	}
}

func TestTargetCorroborationCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unwired := targetCorroborationCSVServer(t, "", targetCorroborationCSVFixture(), nil)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetCorroborationNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := targetCorroborationCSVServer(t, "", targetCorroborationCSVFixture(), &recordingTargetCorroboration{err: errors.New("db down")})
	resp, body = historyGet(t, client, failed.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetCorroborationUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetCorroborationCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	corr := &recordingTargetCorroboration{events: []store.ExternalEvent{{
		Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
	}}}

	open := targetCorroborationCSVServer(t, "", targetCorroborationCSVFixture(), corr)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/corroboration.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := targetCorroborationCSVServer(t, historyTestToken, targetCorroborationCSVFixture(), corr)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/corroboration.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/corroboration.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/corroboration.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "started_at") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/corroboration.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="2-corroboration.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestTargetCorroborationCSVFilename(t *testing.T) {
	t.Parallel()

	if got := targetCorroborationCSVFilename(`say"hi;x`); got != "say_hi_x-corroboration.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := targetCorroborationCSVFilename(".."); got != "target-corroboration.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
