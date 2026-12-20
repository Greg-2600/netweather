package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/logging"
)

func targetLogsCSVFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "2", Name: "Chase", Host: "chase.com", State: board.StateDown},
		board.Target{ID: "3", Name: "United", Host: "united.com", State: board.StateUp},
	)
}

func targetLogsCSVServer(t *testing.T, token string, src board.Source, logs LogDiagnostics) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Logs:      logs,
		Vantage:   "local",
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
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

func readTargetWhyCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(targetWhyCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(targetWhyCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, targetWhyCSVHeader)
	}
	return records
}

// TestTargetWhyCSVExportsPageRecords checks the export against the target
// page's Why? read: the host-filtered debug-and-above 50-line query,
// newest-first order, UTC RFC 3339 times, sorted key=value attributes, RFC
// 4180 quoting with CRLF records, and the page link beside the table.
func TestTargetWhyCSVExportsPageRecords(t *testing.T) {
	t.Parallel()

	zone := time.FixedZone("CET", 2*60*60)
	logs := &diagnosticsCSVLogs{records: []logging.Record{
		{
			Time:      time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
			Level:     slog.LevelInfo,
			LevelName: "INFO",
			Message:   "older line",
			Attrs:     map[string]string{"target": "chase.com"},
		},
		{
			Time:      time.Date(2026, 12, 15, 13, 0, 0, 0, zone),
			Level:     slog.LevelWarn,
			LevelName: "WARN",
			Message:   `probe, "quoted"`,
			Attrs:     map[string]string{"z": "last", "a": `first, "x"`},
		},
		{
			Time:      time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
			Level:     slog.LevelError,
			LevelName: "ERROR",
			Message:   "line\r\nnext line",
			Attrs:     map[string]string{"error": "timeout", "target": "chase.com"},
		},
	}}
	ts := targetLogsCSVServer(t, historyTestToken, targetLogsCSVFixture(), logs)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)
	logs.reset() // the login landing page also samples the ring

	resp, raw := historyGet(t, client, ts.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-logs.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("records are not CRLF-separated")
	}

	calls := logs.snapshot()
	if len(calls) != 1 {
		t.Fatalf("LogRecords calls = %d, want one bounded read", len(calls))
	}
	if calls[0] != (recordedLogRecordsCall{minLevel: slog.LevelDebug, contains: "chase.com", limit: targetWhyLogLimit}) {
		t.Fatalf("LogRecords call = %+v, want debug and above for the target host with limit %d", calls[0], targetWhyLogLimit)
	}

	for _, want := range []string{
		`"probe, ""quoted"""`,
		"\"line\r\nnext line\"",
		`"a=first, ""x"" z=last"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("RFC 4180 quoting missing %q:\n%s", want, raw)
		}
	}

	records := readTargetWhyCSV(t, raw)
	if len(records) != 4 {
		t.Fatalf("records = %d, want header + 3 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"2026-12-15T12:00:00Z", "ERROR", "line\nnext line", "error=timeout target=chase.com"},
		{"2026-12-15T11:00:00Z", "WARN", `probe, "quoted"`, `a=first, "x" z=last`},
		{"2026-12-15T10:00:00Z", "INFO", "older line", "target=chase.com"},
	}
	for i := range want {
		if got := strings.Join(records[i+1], "|"); got != strings.Join(want[i], "|") {
			t.Errorf("row %d = %q, want %q", i+1, got, strings.Join(want[i], "|"))
		}
	}

	// Re-encoding the parsed file with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(records); err != nil {
		t.Fatal(err)
	}
	if again.String() != raw {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", raw)
	}

	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("target page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="target-why-csv"`) ||
		!strings.Contains(page, `href="/targets/2/logs.csv"`) ||
		!strings.Contains(page, "Download target log lines (CSV)") {
		t.Fatalf("target page is missing the Why CSV link:\n%s", page)
	}
	newest := strings.Index(page, "line\r\nnext line")
	if newest < 0 {
		newest = strings.Index(page, "line\nnext line")
	}
	older := strings.Index(page, "older line")
	if newest < 0 || older < 0 || newest > older {
		t.Fatalf("page Why rows are not newest-first (newest=%d older=%d)", newest, older)
	}
	if !strings.Contains(page, `error=timeout target=chase.com`) {
		t.Fatal("page attributes are not in the sorted key=value form the CSV shares")
	}
}

func TestTargetWhyCSVCapsAtFifty(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var many []logging.Record
	for i := 0; i < targetWhyLogLimit+5; i++ {
		many = append(many, logging.Record{
			Time:      base.Add(time.Duration(i) * time.Minute),
			Level:     slog.LevelInfo,
			LevelName: "INFO",
			Message:   fmt.Sprintf("line-%03d", i),
		})
	}
	logs := &diagnosticsCSVLogs{records: many}
	ts := targetLogsCSVServer(t, "", targetLogsCSVFixture(), logs)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	records := readTargetWhyCSV(t, raw)
	if len(records) != targetWhyLogLimit+1 {
		t.Fatalf("records = %d, want header + %d capped rows", len(records), targetWhyLogLimit)
	}
	if records[1][2] != "line-054" || records[targetWhyLogLimit][2] != "line-005" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", records[1][2], records[targetWhyLogLimit][2])
	}
}

func TestTargetWhyCSVEmpty(t *testing.T) {
	t.Parallel()

	ts := targetLogsCSVServer(t, "", targetLogsCSVFixture(), &diagnosticsCSVLogs{})
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-logs.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if want := strings.Join(targetWhyCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}

	// The page still links the empty export when the ring is configured.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/logs.csv"`) {
		t.Fatalf("empty target page did not link the CSV, status %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, "No recent log line names this target.") {
		t.Fatal("empty target page did not state that no line names the target")
	}
}

func TestTargetWhyCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	logs := &diagnosticsCSVLogs{records: []logging.Record{{
		Time:      time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Level:     slog.LevelWarn,
		LevelName: "WARN",
		Message:   "probe failed",
		Attrs:     map[string]string{"target": "chase.com"},
	}}}
	ts := targetLogsCSVServer(t, historyTestToken, targetLogsCSVFixture(), logs)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)
	logs.reset()

	cases := []string{
		"/targets/missing/logs.csv",
		"/targets/a/b/logs.csv",
		"/targets//logs.csv",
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
	if calls := logs.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read the log ring: %+v", calls)
	}

	// A blank id is rejected before the target lookup or reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/targets//logs.csv", nil)
	(&server{deps: Deps{Logs: logs}}).handleTargetLogsCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such target" {
		t.Fatalf("blank id = %d %q, want 404 no such target", rec.Code, rec.Body.String())
	}
	if calls := logs.snapshot(); len(calls) != 0 {
		t.Fatalf("blank id read the log ring: %+v", calls)
	}
}

func TestTargetWhyCSVUnconfigured(t *testing.T) {
	t.Parallel()

	ts := targetLogsCSVServer(t, "", targetLogsCSVFixture(), nil)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != diagnosticsRingNotConfiguredNote {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(targetWhyCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" ||
		strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}

	// The Why panel states the ring is not wired and omits a CSV link that
	// could only answer 503.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK ||
		!strings.Contains(page, `data-testid="no-target-why"`) ||
		!strings.Contains(page, "not wired") {
		t.Fatalf("unconfigured target page = %d", pageResp.StatusCode)
	}
	if strings.Contains(page, `href="/targets/2/logs.csv"`) {
		t.Fatal("target page linked the log CSV without a log ring")
	}
}

type panicLogs struct{}

func (panicLogs) LogRecords(slog.Level, string, int) []logging.Record {
	panic("ring corrupt")
}
func (panicLogs) Diagnostics() logging.Diagnostics { return logging.Diagnostics{} }
func (panicLogs) ActiveScopes() []logging.Scope    { return nil }
func (panicLogs) Subscribe() (<-chan logging.Record, func()) {
	return make(chan logging.Record), func() {}
}

func TestTargetWhyCSVFailedRead(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	secret := "store: SELECT failed on /secret/netweather.db"
	failedSource := targetLogsCSVServer(t, "", failingHistorySource{err: errors.New(secret)}, &diagnosticsCSVLogs{})
	resp, body := historyGet(t, client, failedSource.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("lookup failure status = %d, want 503\n%s", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("lookup failure leaked the internal error:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("lookup failure wrote a CSV: %v", resp.Header)
	}

	failedRead := targetLogsCSVServer(t, "", targetLogsCSVFixture(), panicLogs{})
	resp, body = historyGet(t, client, failedRead.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetWhyUnavailableNote {
		t.Fatalf("failed ring read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "ring corrupt") {
		t.Fatal("internal panic text leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed ring read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetWhyCSVMethodSessionAndHead(t *testing.T) {
	t.Parallel()

	logs := &diagnosticsCSVLogs{records: []logging.Record{{
		Time:      time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Level:     slog.LevelWarn,
		LevelName: "WARN",
		Message:   "probe failed",
		Attrs:     map[string]string{"target": "chase.com"},
	}}}

	open := targetLogsCSVServer(t, "", targetLogsCSVFixture(), logs)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/logs.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := targetLogsCSVServer(t, historyTestToken, targetLogsCSVFixture(), logs)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/logs.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/logs.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "probe failed") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/logs.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="2-logs.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestTargetWhyCSVFilename(t *testing.T) {
	t.Parallel()

	if got := targetWhyCSVFilename(`say"hi;x`); got != "say_hi_x-logs.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := targetWhyCSVFilename(".."); got != "target-logs.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
