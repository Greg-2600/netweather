package web_test

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

var maintenanceCSVHeader = []string{
	"id", "components", "reason", "starts_at", "ends_at", "completed_at", "state",
}

// TestMaintenanceCSV pins the export to the same bounded selection as the
// calendar feed, with RFC 4180 quoting and the derived planned/active/completed
// state.
func TestMaintenanceCSV(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := &icsCalendar{rows: []store.MaintenanceWindow{
		{
			ID: 2, Components: `dns, "edge"`, Reason: "core, \"switch\"\r\nupgrade",
			StartsAt: now.Add(24 * time.Hour), EndsAt: now.Add(26 * time.Hour),
		},
		{
			ID: 1, Components: "cdn", Reason: "provider maintenance",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 3, Components: "edge", Reason: "done recently",
			StartsAt: now.Add(-48 * time.Hour), EndsAt: now.Add(-24 * time.Hour),
			CompletedAt: now.Add(-24 * time.Hour),
		},
		{
			ID: 4, Components: "old", Reason: "completed long ago",
			StartsAt: now.Add(-40 * 24 * time.Hour), EndsAt: now.Add(-39 * 24 * time.Hour),
			CompletedAt: now.Add(-31 * 24 * time.Hour),
		},
		{
			ID: 5, Components: "past", Reason: "ended without completion",
			StartsAt: now.Add(-3 * time.Hour), EndsAt: now.Add(-time.Hour),
		},
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="maintenance.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if reader.limit != 100 || reader.listCalls != 0 {
		t.Fatalf("reader limit = %d, list calls = %d, want one bounded calendar read", reader.limit, reader.listCalls)
	}

	// The hostile fields must be quoted by encoding/csv, not passed through.
	if !strings.Contains(raw, `"dns, ""edge"""`) || !strings.Contains(raw, "\"core, \"\"switch\"\"\r\nupgrade\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", raw)
	}

	rows := readMaintenanceCSV(t, raw)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 selected windows\n%s", len(rows), raw)
	}
	if got := strings.Join(rows[0], ","); got != strings.Join(maintenanceCSVHeader, ",") {
		t.Fatalf("header = %q", got)
	}
	// Newest start first: upcoming, active, then the recent completion. The
	// old completion and the uncompleted window that already ended are out.
	if rows[1][0] != "2" || rows[1][6] != "planned" {
		t.Fatalf("upcoming row = %#v", rows[1])
	}
	if rows[1][1] != `dns, "edge"` || rows[1][2] != "core, \"switch\"\nupgrade" {
		t.Fatalf("escaped fields = %#v", rows[1])
	}
	if rows[1][3] != now.Add(24*time.Hour).Format(time.RFC3339) ||
		rows[1][4] != now.Add(26*time.Hour).Format(time.RFC3339) || rows[1][5] != "" {
		t.Fatalf("upcoming times = %#v", rows[1])
	}
	if rows[2][0] != "1" || rows[2][6] != "active" || rows[2][5] != "" {
		t.Fatalf("active row = %#v", rows[2])
	}
	if rows[3][0] != "3" || rows[3][6] != "completed" ||
		rows[3][5] != now.Add(-24*time.Hour).Format(time.RFC3339) {
		t.Fatalf("completed row = %#v", rows[3])
	}
}

// TestMaintenanceCSVSelectsFromAListReader covers the fallback path where the
// store has no calendar query: the handler applies the same selection itself.
func TestMaintenanceCSVSelectsFromAListReader(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	ts := newICSServer(t, "", &icsList{rows: []store.MaintenanceWindow{
		{ID: 1, Reason: "upcoming", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour)},
		{ID: 2, Reason: "ended", StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour)},
	}})
	client, _ := newClient(t)

	_, raw := getWithAccept(t, client, ts.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	rows := readMaintenanceCSV(t, raw)
	if len(rows) != 2 || rows[1][2] != "upcoming" || rows[1][6] != "planned" {
		t.Fatalf("rows = %#v", rows)
	}
}

func TestMaintenanceCSVEmpty(t *testing.T) {
	t.Parallel()

	ts := newICSServer(t, "", &icsCalendar{})
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	rows := readMaintenanceCSV(t, raw)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for an empty selection", len(rows))
	}
}

func TestMaintenanceCSVReaderFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := newICSServer(t, "", &icsCalendar{err: errors.New(secret)})
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "maintenance windows unavailable" {
		t.Fatalf("reader failure = %d %q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", raw)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v", resp.Header)
	}

	unwired := newICSServer(t, "", nil)
	resp, raw = getWithAccept(t, client, unwired.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "maintenance windows are not configured" {
		t.Fatalf("missing reader = %d %q", resp.StatusCode, raw)
	}
}

func TestMaintenanceCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	one := func() *icsCalendar {
		return &icsCalendar{rows: []store.MaintenanceWindow{{
			ID: 1, Components: "dns", Reason: "visible maintenance",
			StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour),
		}}}
	}
	ts := newICSServer(t, testToken, one())

	_, anonJar := newClient(t)
	anon := noRedirectClient(anonJar)
	resp, _ := getWithAccept(t, anon, ts.URL+"/maintenance.csv", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/maintenance.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client, jar := newClient(t)
	login(t, ts, client, testToken)
	htmlClient := noRedirectClient(jar)
	// A browser Accept still receives the file: /maintenance.csv is not a
	// legacy HTML page and must not redirect to the Atlas.
	resp, raw := getWithAccept(t, htmlClient, ts.URL+"/maintenance.csv", "text/html") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "visible maintenance") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	post, err := htmlClient.Post(ts.URL+"/maintenance.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	head, err := htmlClient.Head(ts.URL + "/maintenance.csv") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := body(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="maintenance.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func readMaintenanceCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(maintenanceCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(maintenanceCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, maintenanceCSVHeader)
	}
	return rows
}
