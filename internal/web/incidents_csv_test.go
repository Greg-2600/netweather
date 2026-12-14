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
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type incidentLogReader struct {
	items    []store.Incident
	err      error
	openOnly bool
	limit    int
	calls    int
}

func (f *incidentLogReader) Incidents(_ context.Context, openOnly bool, limit int) ([]store.Incident, error) {
	f.calls++
	f.openOnly = openOnly
	f.limit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.items, nil
}

func (f *incidentLogReader) IncidentByID(context.Context, string) (store.Incident, []store.Attribution, []string, error) {
	return store.Incident{}, nil, nil, sql.ErrNoRows
}

func incidentCSVServer(t *testing.T, token string, reader IncidentHistory) *httptest.Server {
	t.Helper()

	m := board.NewMemory()
	h, err := New(Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Incidents: reader,
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// TestIncidentsCSV pins the export to the bounded newest-first read behind the
// incidents page and to an RFC 4180 file with the documented columns.
func TestIncidentsCSV(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	reader := &incidentLogReader{items: []store.Incident{
		{
			ID: "inc-open", OpenedAt: base, Verdict: "INCIDENT",
			Scope: "sector", ScopeValue: `air "line", east`,
			Headline:   `5, "6" targets failing`,
			Annotation: "confirmed, \"upstream\"\r\nnext",
		},
		{
			ID: "inc-closed", OpenedAt: base.Add(-time.Hour), ClosedAt: base.Add(-30 * time.Minute),
			Verdict: "DEGRADED", Scope: "cdn", ScopeValue: "akamai",
			Headline: "edge cleared", ClosedReason: "cluster cleared",
		},
	}}
	ts := incidentCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="incidents.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if reader.calls != 1 || reader.openOnly || reader.limit != incidentsCSVLimit {
		t.Fatalf("reader calls=%d openOnly=%v limit=%d, want one bounded list read", reader.calls, reader.openOnly, reader.limit)
	}

	// The hostile fields must be quoted by encoding/csv, not passed through.
	if !strings.Contains(body, `"sector=air ""line"", east"`) ||
		!strings.Contains(body, `"5, ""6"" targets failing"`) ||
		!strings.Contains(body, "\"confirmed, \"\"upstream\"\"\r\nnext\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readIncidentLogCSV(t, body)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header + 2 incidents", len(rows))
	}
	if rows[1][0] != "inc-open" || rows[1][1] != "2026-12-13T10:00:00Z" || rows[1][2] != "" ||
		rows[1][3] != "INCIDENT" || rows[1][4] != `sector=air "line", east` ||
		rows[1][5] != `5, "6" targets failing` || rows[1][6] != "confirmed, \"upstream\"\nnext" {
		t.Fatalf("open row = %#v", rows[1])
	}
	if rows[2][0] != "inc-closed" || rows[2][2] != "2026-12-13T09:30:00Z" ||
		rows[2][4] != "cdn=akamai" || rows[2][6] != "" {
		t.Fatalf("closed row = %#v", rows[2])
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

func TestIncidentsCSVEmptyLog(t *testing.T) {
	t.Parallel()

	reader := &incidentLogReader{}
	ts := incidentCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readIncidentLogCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for an empty log", len(rows))
	}
	if strings.Contains(body, "inc-") {
		t.Fatalf("empty log was padded with invented incidents:\n%s", body)
	}
}

func TestIncidentsCSVReaderFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	reader := &incidentLogReader{err: errors.New(secret)}
	ts := incidentCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident log unavailable" {
		t.Fatalf("reader failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v", resp.Header)
	}
	if reader.calls != 1 {
		t.Fatalf("reader calls = %d, want 1", reader.calls)
	}

	unwired := incidentCSVServer(t, "", nil)
	resp, body = historyGet(t, client, unwired.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "incident log is not configured" {
		t.Fatalf("missing reader = %d %q", resp.StatusCode, body)
	}
}

func TestIncidentsCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	reader := &incidentLogReader{items: []store.Incident{{
		ID: "inc-1", OpenedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
		Verdict: "INCIDENT", Headline: "visible outage",
	}}}
	ts := incidentCSVServer(t, historyTestToken, reader)

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/incidents.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/incidents.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "visible outage") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, body)
	}

	post, err := client.Post(ts.URL+"/incidents.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	req, err := http.NewRequest(http.MethodHead, ts.URL+"/incidents.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="incidents.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func readIncidentLogCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(incidentCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(incidentCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, incidentCSVHeader)
	}
	return rows
}
