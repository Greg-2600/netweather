package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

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

type recordingProvenance struct {
	mu    sync.Mutex
	rows  []store.TargetSource
	err   error
	calls []string
}

func (f *recordingProvenance) TargetSources(_ context.Context, targetID string) ([]store.TargetSource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, targetID)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *recordingProvenance) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func targetSourcesCSVFixture() *board.Memory {
	return board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Country: "US", ASN: 62041,
		State: board.StateDown, Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
	})
}

func targetSourcesCSVServer(t *testing.T, token string, src board.Source, prov ProvenanceReader) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:     src,
		Provenance: prov,
		Token:      token,
		Version:    "test",
		StartedAt:  time.Now(),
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

func readTargetSourcesCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetSourcesCSV checks the export against the target page's read:
// reader order, the full stored hash, RFC 3339 UTC fetched_at (empty when
// unknown), RFC 4180 quoting with CRLF records, and the page link beside the
// Source table.
func TestTargetSourcesCSV(t *testing.T) {
	t.Parallel()

	prov := &recordingProvenance{rows: []store.TargetSource{
		{
			TargetID: "2", Source: `seed, "builtin"`,
			FetchedAt: time.Date(2026, 11, 17, 14, 30, 0, 0, time.FixedZone("CET", 2*60*60)),
			SHA256:    "9f2c1a7b4e8d0356aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		{
			TargetID: "2", Source: "config:ops\nnext",
			SHA256: "abc, \"def\"",
		},
	}}
	ts := targetSourcesCSVServer(t, historyTestToken, targetSourcesCSVFixture(), prov)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/sources.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-sources.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	calls := prov.snapshot()
	if len(calls) != 1 || calls[0] != "2" {
		t.Fatalf("provenance calls = %v, want one read for target 2", calls)
	}

	if !strings.Contains(body, `"seed, ""builtin"""`) ||
		!strings.Contains(body, `"config:ops`+"\r\n"+`next"`) ||
		!strings.Contains(body, `"abc, ""def"""`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readTargetSourcesCSV(t, body)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header + 2 sources", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "source,fetched_at,sha256" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != `seed, "builtin"|2026-11-17T12:30:00Z|9f2c1a7b4e8d0356aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa` {
		t.Fatalf("first row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != "config:ops\nnext||abc, \"def\"" {
		t.Fatalf("second row = %q", got)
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
	if !strings.Contains(page, `href="/targets/2/sources.csv"`) ||
		!strings.Contains(page, `data-testid="target-sources-csv"`) ||
		!strings.Contains(page, "Download provenance (CSV)") {
		t.Fatalf("target page is missing the provenance CSV link:\n%s", page)
	}
}

func TestTargetSourcesCSVEmpty(t *testing.T) {
	t.Parallel()

	prov := &recordingProvenance{}
	ts := targetSourcesCSVServer(t, "", targetSourcesCSVFixture(), prov)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/sources.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readTargetSourcesCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no sources", len(rows))
	}
	want := strings.Join(targetSourcesCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}
	if calls := prov.snapshot(); len(calls) != 1 || calls[0] != "2" {
		t.Fatalf("provenance calls = %v, want one read for target 2", calls)
	}

	// The page still links the file when provenance was read but recorded
	// nothing, so an operator can download the empty result explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/sources.csv"`) {
		t.Fatalf("empty provenance page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetSourcesCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	prov := &recordingProvenance{rows: []store.TargetSource{{
		TargetID: "2", Source: "seed:builtin", SHA256: "abc",
	}}}
	ts := targetSourcesCSVServer(t, historyTestToken, targetSourcesCSVFixture(), prov)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/sources.csv",
		"/targets/a/b/sources.csv",
		"/targets//sources.csv",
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
	if calls := prov.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read provenance: %v", calls)
	}

	// A blank id is rejected before the target lookup or reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/targets//sources.csv", nil)
	(&server{deps: Deps{Provenance: prov}}).handleTargetSourcesCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such target" {
		t.Fatalf("blank id = %d %q, want 404 no such target", rec.Code, rec.Body.String())
	}
	if calls := prov.snapshot(); len(calls) != 0 {
		t.Fatalf("blank id read provenance: %v", calls)
	}
}

func TestTargetSourcesCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unwired := targetSourcesCSVServer(t, "", targetSourcesCSVFixture(), nil)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/sources.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetSourcesNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := targetSourcesCSVServer(t, "", targetSourcesCSVFixture(), &recordingProvenance{err: errors.New("db down")})
	resp, body = historyGet(t, client, failed.URL+"/targets/2/sources.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetSourcesUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetSourcesCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	prov := &recordingProvenance{rows: []store.TargetSource{{
		TargetID: "2", Source: "seed:builtin", SHA256: "9f2c1a7b4e8d0356aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}}}

	open := targetSourcesCSVServer(t, "", targetSourcesCSVFixture(), prov)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/sources.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := targetSourcesCSVServer(t, historyTestToken, targetSourcesCSVFixture(), prov)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/sources.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/sources.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/sources.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "fetched_at") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/sources.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="2-sources.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestTargetSourcesCSVFilename(t *testing.T) {
	t.Parallel()

	if got := targetSourcesCSVFilename(`say"hi;x`); got != "say_hi_x-sources.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := targetSourcesCSVFilename(".."); got != "target-sources.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
