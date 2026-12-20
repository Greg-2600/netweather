package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"encoding/csv"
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

	"github.com/Greg-2600/netweather/internal/logging"
)

type recordedLogRecordsCall struct {
	minLevel slog.Level
	contains string
	limit    int
}

type diagnosticsCSVLogs struct {
	mu      sync.Mutex
	records []logging.Record
	scopes  []logging.Scope
	calls   []recordedLogRecordsCall
}

func (f *diagnosticsCSVLogs) LogRecords(minLevel slog.Level, contains string, limit int) []logging.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedLogRecordsCall{minLevel: minLevel, contains: contains, limit: limit})
	if f.records == nil {
		return nil
	}
	out := make([]logging.Record, len(f.records))
	copy(out, f.records)
	return out
}

func (f *diagnosticsCSVLogs) Diagnostics() logging.Diagnostics { return logging.Diagnostics{} }
func (f *diagnosticsCSVLogs) ActiveScopes() []logging.Scope    { return f.scopes }

func (f *diagnosticsCSVLogs) Subscribe() (<-chan logging.Record, func()) {
	ch := make(chan logging.Record)
	close(ch)
	return ch, func() {}
}

func (f *diagnosticsCSVLogs) snapshot() []recordedLogRecordsCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedLogRecordsCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *diagnosticsCSVLogs) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func diagnosticsCSVServer(t *testing.T, token string, logs LogDiagnostics) *httptest.Server {
	t.Helper()

	m := historyFixture()
	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Logs:      logs,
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

func readDiagnosticsLogsCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(diagnosticsLogsCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(diagnosticsLogsCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, diagnosticsLogsCSVHeader)
	}
	return records
}

// TestDiagnosticsLogsCSVExportsPageRecords checks the export against the
// diagnostics page's read: newest-first order, the debug-and-above 100-row
// query, UTC RFC 3339 times, sorted key=value attributes, and RFC 4180 quoting
// with CRLF records.
func TestDiagnosticsLogsCSVExportsPageRecords(t *testing.T) {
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
			Message:   `warn, "quoted"`,
			Attrs:     map[string]string{"z": "last", "a": `first, "x"`},
		},
		{
			Time:      time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
			Level:     slog.LevelError,
			LevelName: "ERROR",
			Message:   "line\r\nnext line",
			Attrs:     map[string]string{"error": "timeout", "component": "http"},
		},
	}}
	ts := diagnosticsCSVServer(t, historyTestToken, logs)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)
	logs.reset() // the login landing page also samples the ring

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="diagnostics-logs.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("records are not CRLF-separated")
	}

	calls := logs.snapshot()
	if len(calls) != 1 {
		t.Fatalf("LogRecords calls = %d, want one bounded read", len(calls))
	}
	if calls[0] != (recordedLogRecordsCall{minLevel: slog.LevelDebug, contains: "", limit: diagnosticsRecordsLimit}) {
		t.Fatalf("LogRecords call = %+v, want debug and above, no filter, limit %d", calls[0], diagnosticsRecordsLimit)
	}

	for _, want := range []string{
		`"warn, ""quoted"""`,
		"\"line\r\nnext line\"",
		`"a=first, ""x"" z=last"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("RFC 4180 quoting missing %q:\n%s", want, raw)
		}
	}

	records := readDiagnosticsLogsCSV(t, raw)
	if len(records) != 4 {
		t.Fatalf("records = %d, want header + 3 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"2026-12-15T12:00:00Z", "ERROR", "line\nnext line", "component=http error=timeout"},
		{"2026-12-15T11:00:00Z", "WARN", `warn, "quoted"`, `a=first, "x" z=last`},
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

	pageResp, page := historyGet(t, client, ts.URL+"/diagnostics") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="diagnostics-logs-csv"`) ||
		!strings.Contains(page, `href="/diagnostics/logs.csv"`) ||
		!strings.Contains(page, "Download recent records (CSV)") {
		t.Fatalf("diagnostics page is missing the log-ring CSV link:\n%s", page)
	}
	newest := strings.Index(page, "line\r\nnext line")
	if newest < 0 {
		newest = strings.Index(page, "line\nnext line")
	}
	older := strings.Index(page, "older line")
	if newest < 0 || older < 0 || newest > older {
		t.Fatalf("page records are not newest-first (newest=%d older=%d)", newest, older)
	}
	if !strings.Contains(page, `component=http error=timeout`) {
		t.Fatal("page attributes are not in the sorted key=value form the CSV shares")
	}
}

func TestDiagnosticsLogsCSVCapsAtOneHundred(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var many []logging.Record
	for i := 0; i < diagnosticsRecordsLimit+5; i++ {
		many = append(many, logging.Record{
			Time:      base.Add(time.Duration(i) * time.Minute),
			Level:     slog.LevelInfo,
			LevelName: "INFO",
			Message:   fmt.Sprintf("line-%03d", i),
		})
	}
	logs := &diagnosticsCSVLogs{records: many}
	ts := diagnosticsCSVServer(t, "", logs)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	records := readDiagnosticsLogsCSV(t, raw)
	if len(records) != diagnosticsRecordsLimit+1 {
		t.Fatalf("records = %d, want header + %d capped rows", len(records), diagnosticsRecordsLimit)
	}
	if records[1][2] != "line-104" || records[diagnosticsRecordsLimit][2] != "line-005" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", records[1][2], records[diagnosticsRecordsLimit][2])
	}
}

func TestDiagnosticsLogsCSVEmptyRing(t *testing.T) {
	t.Parallel()

	ts := diagnosticsCSVServer(t, "", &diagnosticsCSVLogs{})
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="diagnostics-logs.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if want := strings.Join(diagnosticsLogsCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
}

func TestDiagnosticsLogsCSVUnconfigured(t *testing.T) {
	t.Parallel()

	ts := diagnosticsCSVServer(t, "", nil)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "log ring is not wired") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(diagnosticsLogsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}
}

func TestDiagnosticsLogsCSVMethodSessionAndHead(t *testing.T) {
	t.Parallel()

	logs := &diagnosticsCSVLogs{records: []logging.Record{{
		Time:      time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Level:     slog.LevelWarn,
		LevelName: "WARN",
		Message:   "probe failed",
		Attrs:     map[string]string{"target": "chase.com"},
	}}}

	open := diagnosticsCSVServer(t, "", logs)
	openClient := historyClient(t, true)
	post, err := openClient.Post(open.URL+"/diagnostics/logs.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := diagnosticsCSVServer(t, historyTestToken, logs)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/diagnostics/logs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/diagnostics/logs.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/diagnostics/logs.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: this is not a legacy HTML page
	// that redirects to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = loggedIn.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "probe failed") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/diagnostics/logs.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="diagnostics-logs.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}
