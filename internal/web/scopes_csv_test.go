package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
)

func readDiagnosticsScopesCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(diagnosticsScopesCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(diagnosticsScopesCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, diagnosticsScopesCSVHeader)
	}
	return records
}

// TestDiagnosticsScopesCSVExportsPageOrder checks the export against the
// diagnostics page's read: the ActiveScopes order, the page's comma-joined
// selectors, and RFC 3339 UTC expiries even when the scope carries a zone.
func TestDiagnosticsScopesCSVExportsPageOrder(t *testing.T) {
	t.Parallel()

	zone := time.FixedZone("CET", 2*60*60)
	expiresNewest := time.Date(2026, 12, 15, 16, 0, 0, 0, zone)
	expiresOldest := time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC)
	logs := &diagnosticsCSVLogs{scopes: []logging.Scope{
		{
			ID:        "sc-newest",
			Target:    "chase.com",
			Component: "http",
			Level:     "debug",
			ExpiresAt: expiresNewest,
		},
		{
			ID:         "sc-oldest",
			Vantage:    "tor-de",
			ErrorClass: "tcp_refused",
			Level:      "trace",
			ExpiresAt:  expiresOldest,
		},
	}}
	ts := diagnosticsCSVServer(t, "", logs)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="diagnostics-scopes.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("records are not CRLF-separated")
	}

	records := readDiagnosticsScopesCSV(t, raw)
	if len(records) != 3 {
		t.Fatalf("records = %d, want header + 2 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"sc-newest", "target=chase.com, component=http", "debug", "2026-12-15T14:00:00Z"},
		{"sc-oldest", "vantage=tor-de, error_class=tcp_refused", "trace", "2026-12-15T13:00:00Z"},
	}
	for i := range want {
		if got := strings.Join(records[i+1], "|"); got != strings.Join(want[i], "|") {
			t.Errorf("row %d = %q, want %q", i+1, got, strings.Join(want[i], "|"))
		}
	}
}

func TestDiagnosticsScopesCSVOrdering(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	// ActiveScopes returns newest-first; the export must not re-sort or reverse.
	scopes := []logging.Scope{
		{ID: "b-newer", Target: "united.com", Level: "debug", ExpiresAt: base.Add(2 * time.Hour)},
		{ID: "a-older", Target: "chase.com", Level: "trace", ExpiresAt: base.Add(time.Hour)},
	}
	logs := &diagnosticsCSVLogs{scopes: scopes}
	ts := diagnosticsCSVServer(t, "", logs)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	records := readDiagnosticsScopesCSV(t, raw)
	if len(records) != 3 || records[1][0] != "b-newer" || records[2][0] != "a-older" {
		t.Fatalf("rows = %#v, want ActiveScopes order b-newer then a-older", records)
	}

	// The page renders the same order and selector text.
	pageResp, page := historyGet(t, client, ts.URL+"/diagnostics") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics page = %d", pageResp.StatusCode)
	}
	newer := strings.Index(page, "b-newer")
	older := strings.Index(page, "a-older")
	if newer < 0 || older < 0 || newer > older {
		t.Fatalf("page scopes are not in ActiveScopes order (newer=%d older=%d)", newer, older)
	}
}

func TestDiagnosticsScopesCSVQuoting(t *testing.T) {
	t.Parallel()

	hostileID := `id, "x"`
	hostileTarget := "say \"hi\",\r\nnext"
	hostileComponent := "http, \"y\""
	hostileLevel := "debug, \"z\""
	expires := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	logs := &diagnosticsCSVLogs{scopes: []logging.Scope{{
		ID:        hostileID,
		Target:    hostileTarget,
		Component: hostileComponent,
		Level:     hostileLevel,
		ExpiresAt: expires,
	}}}
	ts := diagnosticsCSVServer(t, "", logs)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, `"id, ""x"""`) ||
		!strings.Contains(raw, `say ""hi"",`+"\r\n"+`next`) ||
		!strings.Contains(raw, `"debug, ""z"""`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", raw)
	}

	records := readDiagnosticsScopesCSV(t, raw)
	if len(records) != 2 {
		t.Fatalf("records = %d, want header + row", len(records))
	}
	if records[1][0] != hostileID ||
		records[1][1] != "target=say \"hi\",\nnext, component=http, \"y\"" ||
		records[1][2] != hostileLevel ||
		records[1][3] != "2026-12-15T12:00:00Z" {
		t.Fatalf("quoted cells = %#v", records[1])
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
}

func TestDiagnosticsScopesCSVEmpty(t *testing.T) {
	t.Parallel()

	ts := diagnosticsCSVServer(t, "", &diagnosticsCSVLogs{})
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="diagnostics-scopes.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if want := strings.Join(diagnosticsScopesCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
}

func TestDiagnosticsScopesCSVUnconfigured(t *testing.T) {
	t.Parallel()

	ts := diagnosticsCSVServer(t, "", nil)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "log ring is not wired") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(diagnosticsScopesCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}
}

func TestDiagnosticsScopesCSVMethodSessionAndHead(t *testing.T) {
	t.Parallel()

	logs := &diagnosticsCSVLogs{scopes: []logging.Scope{{
		ID:        "sc-1",
		Target:    "chase.com",
		Level:     "debug",
		ExpiresAt: time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC),
	}}}

	open := diagnosticsCSVServer(t, "", logs)
	openClient := historyClient(t, true)
	post, err := openClient.Post(open.URL+"/diagnostics/scopes.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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
	resp, raw := historyGet(t, loose, gated.URL+"/diagnostics/scopes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/diagnostics/scopes.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/diagnostics/scopes.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "sc-1") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/diagnostics/scopes.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="diagnostics-scopes.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestDiagnosticsScopesCSVLinkOnDiagnosticsPage(t *testing.T) {
	t.Parallel()

	logs := &diagnosticsCSVLogs{scopes: []logging.Scope{{
		ID:        "sc-1",
		Target:    "chase.com",
		Level:     "debug",
		ExpiresAt: time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC),
	}}}
	ts := diagnosticsCSVServer(t, "", logs)
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/diagnostics") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="diagnostics-scopes-csv"`) ||
		!strings.Contains(page, `href="/diagnostics/scopes.csv"`) {
		t.Fatalf("diagnostics page has no active-scopes CSV link:\n%s", page)
	}
}
