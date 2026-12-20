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
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// boardCSVFixture is deliberately not in board severity order. The export
// promises source order, so a severity sort would reorder this fixture and fail
// the test even though it contains the same rows.
func boardCSVFixture() *board.Memory {
	return board.NewMemory(
		board.Target{
			ID: "z-down", Name: `Zeta, "quoted"`, Host: "z.example",
			Class: "airline", Country: "us", Sector: `air "line", east`,
			State: board.StateDown, Stage: "http",
			ErrorClass: `http, "500"`, Detail: "latest, \"sentence\"\r\nsecond",
		},
		board.Target{
			ID: "a-up", Name: "Alpha", Host: "a.example",
			Class: "bank", Country: "de", Sector: "financial/banking",
			State: board.StateUp, Stage: "tls", Detail: "ok",
		},
		board.Target{
			ID: "m-blocked", Name: "Mike", Host: "m.example",
			Class: "retail", Country: "jp", Sector: "retail",
			State: board.StateBlocked, Stage: "http",
			ErrorClass: "challenge: header:x-amzn-waf-action",
			Detail:     "challenge: header:x-amzn-waf-action",
		},
		board.Target{
			ID: "k-degraded", Name: "Kilo", Host: "k.example",
			Class: "media", Country: "fr", Sector: "media",
			State: board.StateDegraded, Stage: "http",
			ErrorClass: "tls_cert_untrusted", Detail: "certificate expiring",
		},
	)
}

func boardCSVServer(t *testing.T, token string, src board.Source) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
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

// TestBoardCSVExportsTheSourceOrderedFleet pins the file to the same target
// fields the board carries, in source order, with RFC 4180 quoting.
func TestBoardCSVExportsTheSourceOrderedFleet(t *testing.T) {
	t.Parallel()

	ts := boardCSVServer(t, "", boardCSVFixture())
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/board.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="board.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	// Hostile fields must be quoted by encoding/csv, not passed through.
	if !strings.Contains(body, `"Zeta, ""quoted"""`) ||
		!strings.Contains(body, `"air ""line"", east"`) ||
		!strings.Contains(body, `"http, ""500"""`) ||
		!strings.Contains(body, "\"latest, \"\"sentence\"\"\r\nsecond\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readBoardCSV(t, body)
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want header + 4 targets", len(rows))
	}
	wantIDs := []string{"z-down", "a-up", "m-blocked", "k-degraded"}
	for i, want := range wantIDs {
		if rows[i+1][0] != want {
			t.Fatalf("row %d id = %q, want source order %q", i+1, rows[i+1][0], want)
		}
	}

	if got := rows[1]; got[1] != `Zeta, "quoted"` || got[2] != "z.example" ||
		got[3] != "airline" || got[4] != "US" || got[5] != `air "line", east` ||
		got[6] != "Down" || got[7] != "http" || got[8] != `http, "500"` ||
		got[9] != "latest, \"sentence\"\nsecond" {
		t.Fatalf("down row = %#v", got)
	}
	if rows[2][4] != "DE" || rows[2][6] != "Up" || rows[2][7] != "tls" || rows[2][9] != "ok" {
		t.Fatalf("up row = %#v", rows[2])
	}
	// The tile labels a challenge as "Bot challenge" while the stored state
	// stays blocked; the snapshot carries the label the operator sees.
	if rows[3][6] != "Bot challenge" || rows[3][8] != "challenge: header:x-amzn-waf-action" {
		t.Fatalf("challenge row = %#v", rows[3])
	}
	if rows[4][6] != "Degraded" || rows[4][8] != "tls_cert_untrusted" {
		t.Fatalf("degraded row = %#v", rows[4])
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
}

// TestBoardCSVHonoursBoardFilters checks the same focus, country, and region
// selection the board applies, and that group and density do not change the
// file's rows or order.
func TestBoardCSVHonoursBoardFilters(t *testing.T) {
	t.Parallel()

	ts := boardCSVServer(t, "", boardCSVFixture())
	client := historyClient(t, true)

	cases := []struct {
		name string
		url  string
		want []string
	}{
		{name: "all", url: "/board.csv", want: []string{"z-down", "a-up", "m-blocked", "k-degraded"}},
		{name: "focus", url: "/board.csv?focus=problems", want: []string{"z-down", "k-degraded"}},
		{name: "focus alias", url: "/board.csv?focus=problem", want: []string{"z-down", "k-degraded"}},
		{name: "country", url: "/board.csv?country=us", want: []string{"z-down"}},
		{name: "country case", url: "/board.csv?country=DE", want: []string{"a-up"}},
		{name: "region", url: "/board.csv?region=Europe", want: []string{"a-up", "k-degraded"}},
		{name: "region compact", url: "/board.csv?region=north-america", want: []string{"z-down"}},
		{name: "focus and country", url: "/board.csv?focus=problems&country=fr", want: []string{"k-degraded"}},
		{name: "layout only", url: "/board.csv?group=country&density=comfortable", want: []string{"z-down", "a-up", "m-blocked", "k-degraded"}},
		{name: "plain density and show", url: "/board.csv?group=state&density=comfortable&show=sector:1", want: []string{"z-down", "a-up", "m-blocked", "k-degraded"}},
		{name: "unknown region ignored", url: "/board.csv?region=atlantis", want: []string{"z-down", "a-up", "m-blocked", "k-degraded"}},
		{name: "no match", url: "/board.csv?country=zz", want: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := historyGet(t, client, ts.URL+tc.url) //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d\n%s", resp.StatusCode, body)
			}
			rows := readBoardCSV(t, body)
			var got []string
			for _, row := range rows[1:] {
				got = append(got, row[0])
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("ids = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBoardCSVEmptyFleet(t *testing.T) {
	t.Parallel()

	ts := boardCSVServer(t, "", board.NewMemory())
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/board.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readBoardCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for an empty fleet", len(rows))
	}
}

type failingBoardCSVSource struct{ err error }

func (f failingBoardCSVSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func TestBoardCSVReaderFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := boardCSVServer(t, "", failingBoardCSVSource{err: errors.New(secret)})
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/board.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "board unavailable" {
		t.Fatalf("reader failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v", resp.Header)
	}
}

func TestBoardCSVWithoutSource(t *testing.T) {
	t.Parallel()

	s := &server{
		deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		auth: newAuthenticator(""),
		now:  time.Now,
	}
	rec := httptest.NewRecorder()
	s.handleBoardCSV(rec, httptest.NewRequest(http.MethodGet, "/board.csv", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != "board is not configured" {
		t.Fatalf("missing source = %d %q", rec.Code, rec.Body.String())
	}
}

func TestBoardCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	ts := boardCSVServer(t, historyTestToken, boardCSVFixture())

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/board.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/board.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/board.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: /board.csv is not a legacy HTML
	// page and must not redirect to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "z-down") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, body)
	}

	post, err := client.Post(ts.URL+"/board.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/board.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Do(headReq) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="board.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func readBoardCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(boardCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(boardCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, boardCSVHeader)
	}
	return rows
}
