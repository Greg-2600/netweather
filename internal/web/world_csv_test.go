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
	"github.com/Greg-2600/netweather/internal/store"
)

func worldCSVFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "us-up", Country: " us ", State: board.StateUp},
		board.Target{ID: "us-down", Country: "US", State: board.StateDown},
		board.Target{ID: "us-degraded", Country: "US", State: board.StateDegraded},
		board.Target{ID: "de-blocked", Country: "DE", State: board.StateBlocked},
		board.Target{ID: "de-unknown", Country: "DE", State: board.StateUnknown},
		board.Target{ID: "fr-unknown", Country: "FR", State: board.StateUnknown},
		board.Target{ID: "fr-upreach", Country: "FR", State: board.StateUpReachability},
		board.Target{ID: "jp-config", Country: "JP", State: board.StateConfigError},
		board.Target{ID: "jp-unmeas", Country: "JP", State: board.StateUnmeasurable},
		board.Target{ID: "au-up", Country: "AU", State: board.StateUp},
		board.Target{ID: "ca-up", Country: "CA", State: board.StateUp},
		board.Target{ID: "quoted-up", Country: `zz, "quoted"`, State: board.StateUp},
	)
}

type worldCSVEvents struct {
	events map[string]store.ExternalEvent
	err    error
}

func (f *worldCSVEvents) RecentCountryEvents(context.Context, time.Time) (map[string]store.ExternalEvent, error) {
	return f.events, f.err
}

type worldCSVLevels struct {
	levels map[string]store.CountryLevel
	err    error
}

func (f *worldCSVLevels) CountryLevels(context.Context) (map[string]store.CountryLevel, error) {
	return f.levels, f.err
}

func worldCSVServer(t *testing.T, token string, src board.Source,
	events CountryEvents, levels CountryLevels,
) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        src,
		CountryEvents: events,
		CountryLevels: levels,
		Token:         token,
		Version:       "test",
		StartedAt:     time.Now(),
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

// TestWorldCSVExportsTheWorldRows pins the file to the same worst-first country
// rows, per-state counts, feed overlay, and bounded level fields the world page
// renders, with RFC 4180 quoting.
func TestWorldCSVExportsTheWorldRows(t *testing.T) {
	t.Parallel()

	events := &worldCSVEvents{events: map[string]store.ExternalEvent{
		"US": {Feed: "ioda", Kind: "outage", Severity: 0.87, Country: "US"},
		"DE": {Feed: `ris-live, "bgp"`, Kind: "withdrawal", Severity: 1, Country: "DE"},
	}}
	levels := &worldCSVLevels{levels: map[string]store.CountryLevel{
		"US": {Country: "US", Level: 0.92, Score: 56448000, Source: "ioda-summary"},
		"DE": {Country: "DE", Level: 0.5, Score: 1234, Source: `source, "quoted"`},
	}}
	ts := worldCSVServer(t, "", worldCSVFixture(), events, levels)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/world.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="world.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	// Hostile fields must be quoted by encoding/csv, not passed through.
	for _, want := range []string{
		`"ris-live, ""bgp"" withdrawal"`,
		`"source, ""quoted"""`,
		`"ZZ, ""QUOTED"""`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RFC 4180 quoting missing %q:\n%s", want, body)
		}
	}

	rows := readWorldCSV(t, body)
	if len(rows) != 8 {
		t.Fatalf("rows = %d, want header + 7 countries\n%s", len(rows), body)
	}
	// Worst state first, then code: Down, Blocked, Unknown, Config error, Up.
	wantCodes := []string{"US", "DE", "FR", "JP", "AU", "CA", `ZZ, "QUOTED"`}
	for i, want := range wantCodes {
		if rows[i+1][0] != want {
			t.Fatalf("row %d code = %q, want %q (worst-first order)", i+1, rows[i+1][0], want)
		}
	}

	if got := rows[1]; got[1] != "3" || got[2] != "Down" ||
		got[3] != "1" || got[4] != "1" || got[5] != "0" || got[6] != "0" ||
		got[7] != "0" || got[8] != "0" || got[9] != "0" || got[10] != "1" ||
		got[11] != "ioda outage" || got[12] != "0.87" ||
		got[13] != "0.92" || got[14] != "ioda-summary" || got[15] != "56.4M" {
		t.Fatalf("US row = %#v", got)
	}
	if got := rows[2]; got[1] != "2" || got[2] != "Blocked" ||
		got[5] != "1" || got[6] != "1" ||
		got[11] != `ris-live, "bgp" withdrawal` || got[12] != "1.00" ||
		got[13] != "0.50" || got[14] != `source, "quoted"` || got[15] != "1.2K" {
		t.Fatalf("DE row = %#v", got)
	}
	if got := rows[3]; got[1] != "2" || got[2] != "Unknown" ||
		got[6] != "1" || got[9] != "1" || got[11] != "" || got[13] != "" {
		t.Fatalf("FR row = %#v", got)
	}
	if got := rows[4]; got[1] != "2" || got[2] != "Config error" ||
		got[7] != "1" || got[8] != "1" {
		t.Fatalf("JP row = %#v", got)
	}
	if got := rows[5]; got[1] != "1" || got[2] != "Up" || got[10] != "1" || got[11] != "" {
		t.Fatalf("AU row = %#v", got)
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

func TestWorldCSVEmptyWorld(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "NoGeo", Host: "nogeo.example", State: board.StateUp},
	)
	ts := worldCSVServer(t, "", m, nil, nil)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/world.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readWorldCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone when no country has a target", len(rows))
	}
}

type worldCSVFailingSource struct{ err error }

func (f worldCSVFailingSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func TestWorldCSVSnapshotFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := worldCSVServer(t, "", worldCSVFailingSource{err: errors.New(secret)}, nil, nil)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/world.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "world unavailable" {
		t.Fatalf("snapshot failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("snapshot failure leaked the internal error:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("snapshot failure returned a CSV: %v", resp.Header)
	}
}

func TestWorldCSVWithoutSource(t *testing.T) {
	t.Parallel()

	s := &server{
		deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		auth: newAuthenticator(""),
		now:  time.Now,
	}
	rec := httptest.NewRecorder()
	s.handleWorldCSV(rec, httptest.NewRequest(http.MethodGet, "/world.csv", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != "world is not configured" {
		t.Fatalf("missing source = %d %q", rec.Code, rec.Body.String())
	}
}

func TestWorldCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	events := &worldCSVEvents{events: map[string]store.ExternalEvent{
		"US": {Feed: "ioda", Kind: "outage", Severity: 0.87, Country: "US"},
	}}
	ts := worldCSVServer(t, historyTestToken, worldCSVFixture(), events, nil)

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/world.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/world.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/world.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: /world.csv is not a legacy HTML
	// page and must not redirect to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "US,3,Down") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, body)
	}

	post, err := client.Post(ts.URL+"/world.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/world.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="world.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func readWorldCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(worldCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(worldCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, worldCSVHeader)
	}
	return rows
}
