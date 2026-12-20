package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
)

func TestMaintenanceFeedEscape(t *testing.T) {
	t.Parallel()

	start := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	reason := "core, switch; upgrade\\path\r\nsecond\x01 line <tag>"
	components := "dns, cdn=akamai; edge"
	reader := &icsCalendar{rows: []store.MaintenanceWindow{{
		ID: 7, Components: components, Reason: reason,
		StartsAt: start, EndsAt: start.Add(2 * time.Hour),
	}}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	assertICSContentType(t, resp)

	events := parseICS(t, raw)
	if len(events) != 1 {
		t.Fatalf("events = %d\n%s", len(events), raw)
	}
	ev := events[0]
	if ev.UID != "tag:netweather,2026:maintenance:7" {
		t.Fatalf("UID = %q", ev.UID)
	}
	if !strings.Contains(raw, `UID:tag:netweather\,2026:maintenance:7`) {
		t.Fatalf("UID comma was not escaped:\n%s", raw)
	}
	// The control and the CR are dropped; the newline is kept. The rest,
	// including the backslash and the angle brackets, round-trips.
	if ev.Summary != "core, switch; upgrade\\path\nsecond line <tag>" {
		t.Fatalf("summary = %q", ev.Summary)
	}
	if ev.Description != "Affected: "+components {
		t.Fatalf("description = %q", ev.Description)
	}
	if strings.Contains(raw, "&lt;") || strings.Contains(raw, "\x01") {
		t.Fatalf("calendar was HTML-escaped or kept a control:\n%s", raw)
	}
	if ev.Status != "CONFIRMED" {
		t.Fatalf("status = %q", ev.Status)
	}
	assertICSTime(t, ev.Start, start)
	assertICSTime(t, ev.End, start.Add(2*time.Hour))
}

func TestMaintenanceFeedFold(t *testing.T) {
	t.Parallel()

	start := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	// SUMMARY: is 8 octets. 67 ASCII characters fill the 75-octet line with
	// nothing left over, so that summary is not folded. One more character
	// forces a continuation, and a rune that would straddle the fold stays
	// whole on the next line.
	exact := strings.Repeat("a", 67)
	over := strings.Repeat("b", 68)
	boundary := strings.Repeat("c", 66) + "日" + "d"
	long := strings.Repeat("日", 40)

	cases := []struct {
		name   string
		reason string
		folded bool
	}{
		{name: "exact line", reason: exact, folded: false},
		{name: "one octet over", reason: over, folded: true},
		{name: "rune on the boundary", reason: boundary, folded: true},
		{name: "multibyte run", reason: long, folded: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := &icsCalendar{rows: []store.MaintenanceWindow{{
				ID: 1, Components: "dns", Reason: tc.reason,
				StartsAt: start, EndsAt: start.Add(time.Hour),
			}}}
			ts := newICSServer(t, "", reader)
			client, _ := newClient(t)
			resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
			}
			events := parseICS(t, raw)
			if len(events) != 1 || events[0].Summary != tc.reason {
				t.Fatalf("summary = %+v", events)
			}
			continuations := 0
			for _, line := range icsLines(t, raw) {
				if strings.HasPrefix(line, " ") {
					continuations++
				}
			}
			if tc.folded && continuations == 0 {
				t.Fatal("long summary was not folded")
			}
			if !tc.folded && continuations != 0 {
				t.Fatalf("short summary was folded (%d continuations)", continuations)
			}
		})
	}
}

func TestMaintenanceFeedOrder(t *testing.T) {
	t.Parallel()

	base := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	reader := &icsCalendar{rows: []store.MaintenanceWindow{
		{ID: 1, Components: "dns", Reason: "early", StartsAt: base, EndsAt: base.Add(time.Hour)},
		{ID: 5, Components: "dns", Reason: "late-high", StartsAt: base.Add(3 * time.Hour), EndsAt: base.Add(4 * time.Hour)},
		{ID: 4, Components: "dns", Reason: "late-low", StartsAt: base.Add(3 * time.Hour), EndsAt: base.Add(4 * time.Hour)},
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	_, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	events := parseICS(t, raw)
	var got []string
	for _, ev := range events {
		got = append(got, ev.Summary)
	}
	want := []string{"late-high", "late-low", "early"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if reader.limit != 100 {
		t.Fatalf("calendar limit = %d, want 100", reader.limit)
	}
	if reader.listCalls != 0 {
		t.Fatalf("list reader was called %d times", reader.listCalls)
	}
}

func TestMaintenanceFeedBound(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	rows := make([]store.MaintenanceWindow, 0, 105)
	for i := 1; i <= 105; i++ {
		start := now.Add(time.Duration(i) * time.Hour)
		rows = append(rows, store.MaintenanceWindow{
			ID: int64(i), Components: "dns", Reason: fmt.Sprintf("w-%03d", i),
			StartsAt: start, EndsAt: start.Add(30 * time.Minute),
		})
	}
	ts := newICSServer(t, "", &icsCalendar{rows: rows})
	client, _ := newClient(t)
	_, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	events := parseICS(t, raw)
	if len(events) != 100 {
		t.Fatalf("events = %d, want 100", len(events))
	}
	if events[0].Summary != "w-105" || events[99].Summary != "w-006" {
		t.Fatalf("bounds = %s .. %s", events[0].Summary, events[99].Summary)
	}
	for _, ev := range events {
		if ev.Summary == "w-001" || ev.UID == "tag:netweather,2026:maintenance:1" {
			t.Fatal("the oldest start survived the cap")
		}
	}
}

func TestMaintenanceFeedSelection(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	rows := []store.MaintenanceWindow{
		{ID: 1, Reason: "upcoming", Components: "dns", StartsAt: now.Add(24 * time.Hour), EndsAt: now.Add(26 * time.Hour)},
		{ID: 2, Reason: "active", Components: "cdn", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		{ID: 3, Reason: "done-recent", Components: "edge", StartsAt: now.Add(-48 * time.Hour), EndsAt: now.Add(-24 * time.Hour), CompletedAt: now.Add(-24 * time.Hour)},
		{ID: 4, Reason: "done-inside", Components: "edge", StartsAt: now.Add(-40 * 24 * time.Hour), EndsAt: now.Add(-39 * 24 * time.Hour), CompletedAt: now.Add(-30*24*time.Hour + time.Hour)},
		{ID: 5, Reason: "done-old", Components: "old", StartsAt: now.Add(-40 * 24 * time.Hour), EndsAt: now.Add(-39 * 24 * time.Hour), CompletedAt: now.Add(-31 * 24 * time.Hour)},
		{ID: 6, Reason: "ended", Components: "past", StartsAt: now.Add(-3 * time.Hour), EndsAt: now.Add(-time.Hour)},
		{ID: 7, Reason: "ends-now", Components: "boundary", StartsAt: now.Add(-2 * time.Hour), EndsAt: now},
		{ID: 8, Reason: "   ", Components: "   ", StartsAt: now.Add(2 * time.Hour), EndsAt: now.Add(3 * time.Hour)},
	}
	// The list-only reader exercises the fallback path. Selection still
	// happens in the handler, so a superset from the page list cannot leak.
	ts := newICSServer(t, "", &icsList{rows: rows})
	client, _ := newClient(t)
	_, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	events := parseICS(t, raw)

	got := map[string]icsEvent{}
	var order []string
	for _, ev := range events {
		got[ev.Summary] = ev
		order = append(order, ev.Summary)
	}
	for _, gone := range []string{"done-old", "ended", "ends-now"} {
		if _, ok := got[gone]; ok {
			t.Errorf("feed included %s", gone)
		}
	}
	for _, summary := range []string{"upcoming", "active", "done-recent", "done-inside"} {
		if _, ok := got[summary]; !ok {
			t.Errorf("feed missing %s", summary)
		}
	}
	if got["upcoming"].Status != "CONFIRMED" || got["active"].Status != "CONFIRMED" {
		t.Fatalf("planned status = %q %q", got["upcoming"].Status, got["active"].Status)
	}
	if got["done-recent"].Status != "COMPLETED" || got["done-inside"].Status != "COMPLETED" {
		t.Fatalf("completed status = %q %q", got["done-recent"].Status, got["done-inside"].Status)
	}
	if got["upcoming"].Description != "Affected: dns" || got["active"].Description != "Affected: cdn" {
		t.Fatalf("descriptions = %q %q", got["upcoming"].Description, got["active"].Description)
	}
	blank, ok := got["Maintenance"]
	if !ok || blank.Description != "Affected: none recorded" || blank.Status != "CONFIRMED" {
		t.Fatalf("blank window = %+v", blank)
	}
	wantOrder := []string{"upcoming", "Maintenance", "active", "done-recent", "done-inside"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
}

func TestMaintenanceFeedIsStable(t *testing.T) {
	t.Parallel()

	start := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	reader := &icsCalendar{rows: []store.MaintenanceWindow{{
		ID: 3, Components: "dns, cdn=akamai", Reason: "core switch upgrade",
		StartsAt: start, EndsAt: start.Add(2 * time.Hour),
	}}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	_, first := getWithAccept(t, client, ts.URL+"/maintenance.ics", "")  //nolint:bodyclose // body() closes it
	_, second := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	a := parseICS(t, first)
	b := parseICS(t, second)
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("events = %d and %d", len(a), len(b))
	}
	// DTSTAMP is the time the document was built, so two reads can disagree
	// by a second. Every other field is the window and must stay put.
	a[0].Stamp, b[0].Stamp = "", ""
	if a[0] != b[0] {
		t.Fatalf("feed changed between reads:\n%+v\n%+v", a, b)
	}
	if a[0].UID != "tag:netweather,2026:maintenance:3" || a[0].Status != "CONFIRMED" {
		t.Fatalf("event = %+v", a[0])
	}
}

func TestMaintenanceFeedAccess(t *testing.T) {
	t.Parallel()

	start := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	one := func() *icsCalendar {
		return &icsCalendar{rows: []store.MaintenanceWindow{{
			ID: 1, Components: "dns", Reason: "visible maintenance",
			StartsAt: start, EndsAt: start.Add(2 * time.Hour),
		}}}
	}

	t.Run("session matches the incidents list", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, testToken, one())
		_, jar := newClient(t)
		anon := noRedirectClient(jar)

		feedResp, feedBody := getWithAccept(t, anon, ts.URL+"/maintenance.ics", "text/html") //nolint:bodyclose // body() closes it
		atomResp, _ := getWithAccept(t, anon, ts.URL+"/incidents.atom", "text/html")         //nolint:bodyclose // body() closes it
		if feedResp.StatusCode != atomResp.StatusCode {
			t.Fatalf("anonymous calendar %d, atom %d", feedResp.StatusCode, atomResp.StatusCode)
		}
		if feedResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("anonymous calendar status = %d, want 303\n%s", feedResp.StatusCode, feedBody)
		}
		if loc := feedResp.Header.Get("Location"); loc != "/login?next=%2Fmaintenance.ics" {
			t.Fatalf("anonymous calendar location = %q", loc)
		}
		if strings.Contains(feedBody, "BEGIN:VCALENDAR") || strings.Contains(feedBody, "visible maintenance") {
			t.Fatalf("anonymous response carried the calendar:\n%s", feedBody)
		}

		listResp, _ := getWithAccept(t, anon, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
		if listResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("anonymous incidents list status = %d, want 303", listResp.StatusCode)
		}

		client, jar := newClient(t)
		login(t, ts, client, testToken)
		htmlClient := noRedirectClient(jar)
		resp, raw := getWithAccept(t, htmlClient, ts.URL+"/maintenance.ics", "text/html") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("authenticated calendar status = %d\n%s", resp.StatusCode, raw)
		}
		assertICSContentType(t, resp)
		if !strings.Contains(raw, "visible maintenance") || !strings.Contains(raw, "BEGIN:VCALENDAR") {
			t.Fatalf("authenticated calendar missing the window:\n%s", raw)
		}
	})

	t.Run("open when the incidents list is open", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", one())
		client, _ := newClient(t)
		feedResp, feedBody := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
		atomResp, _ := getWithAccept(t, client, ts.URL+"/incidents.atom", "")         //nolint:bodyclose // body() closes it
		listResp, listBody := getWithAccept(t, client, ts.URL+"/incidents", "")       //nolint:bodyclose // body() closes it
		if feedResp.StatusCode != http.StatusOK || atomResp.StatusCode != http.StatusOK || listResp.StatusCode != http.StatusOK {
			t.Fatalf("calendar %d atom %d list %d", feedResp.StatusCode, atomResp.StatusCode, listResp.StatusCode)
		}
		const link = `<link rel="alternate" type="application/atom+xml" title="Incidents" href="/incidents.atom">
  <link rel="alternate" type="text/calendar" title="Maintenance" href="/maintenance.ics">`
		if !strings.Contains(listBody, link) {
			t.Fatalf("incidents list is missing the calendar link beside the Atom link:\n%s", listBody)
		}
		assertICSContentType(t, feedResp)
		assertIncidentPageHeaders(t, client, ts, feedResp)
		if !strings.Contains(feedBody, "visible maintenance") {
			t.Fatalf("open calendar missing the window:\n%s", feedBody)
		}
	})

	t.Run("head", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", one())
		client, _ := newClient(t)
		resp, err := client.Head(ts.URL + "/maintenance.ics") //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		atomResp, err := client.Head(ts.URL + "/incidents.atom") //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, atomResp)
		if resp.StatusCode != atomResp.StatusCode {
			t.Fatalf("HEAD calendar %d, atom %d", resp.StatusCode, atomResp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HEAD status = %d", resp.StatusCode)
		}
		assertICSContentType(t, resp)
		if page != "" {
			t.Fatalf("HEAD body = %q", page)
		}
	})

	t.Run("method", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", one())
		client, _ := newClient(t)
		resp, err := client.PostForm(ts.URL+"/maintenance.ics", url.Values{}) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		atomResp, err := client.PostForm(ts.URL+"/incidents.atom", url.Values{}) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, atomResp)
		if resp.StatusCode != atomResp.StatusCode {
			t.Fatalf("POST calendar %d, atom %d", resp.StatusCode, atomResp.StatusCode)
		}
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("POST status = %d\n%s", resp.StatusCode, page)
		}
		if allow := resp.Header.Get("Allow"); allow != atomResp.Header.Get("Allow") || allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, atom %q", allow, atomResp.Header.Get("Allow"))
		}
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("error response dropped security headers: %v", resp.Header)
		}
	})

	t.Run("reader missing", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", nil)
		client, _ := newClient(t)
		resp, page := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "maintenance windows are not configured") {
			t.Fatalf("status %d body %q", resp.StatusCode, page)
		}
	})

	t.Run("read error", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", &icsCalendar{err: errors.New("db down")})
		client, _ := newClient(t)
		resp, page := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "maintenance windows unavailable") {
			t.Fatalf("status %d body %q", resp.StatusCode, page)
		}
		if strings.Contains(page, "db down") || strings.Contains(page, "BEGIN:VCALENDAR") {
			t.Fatalf("error response leaked detail: %q", page)
		}
	})

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		ts := newICSServer(t, "", &icsCalendar{})
		client, _ := newClient(t)
		resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
		}
		events := parseICS(t, raw)
		if len(events) != 0 {
			t.Fatalf("events = %+v", events)
		}
		if !strings.Contains(raw, "BEGIN:VCALENDAR") || strings.Contains(raw, "BEGIN:VEVENT") {
			t.Fatalf("empty calendar = %q", raw)
		}
	})
}

func newICSServer(t *testing.T, token string, maint web.MaintenanceWindowReader) *httptest.Server {
	t.Helper()
	return newFeedServer(t, token, "", board.NewMemory(), &atomLog{}, maint)
}

// icsCalendar is a maintenance reader that can answer the calendar query.
// The list method returns a different row so a test can see which one ran.
type icsCalendar struct {
	rows      []store.MaintenanceWindow
	err       error
	limit     int
	listCalls int
}

func (f *icsCalendar) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	f.listCalls++
	return []store.MaintenanceWindow{{
		ID: 99, Components: "list", Reason: "from-the-list",
		StartsAt: time.Now().Add(time.Hour), EndsAt: time.Now().Add(2 * time.Hour),
	}}, nil
}

func (f *icsCalendar) MaintenanceCalendar(_ context.Context, _ time.Time, limit int) ([]store.MaintenanceWindow, error) {
	f.limit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

// icsList is the incidents-page reader without the calendar query.
type icsList struct {
	rows []store.MaintenanceWindow
}

func (f *icsList) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	return f.rows, nil
}

func assertICSContentType(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("Content-Type"); got != "text/calendar; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
}

type icsEvent struct {
	UID         string
	Stamp       string
	Start       string
	End         string
	Summary     string
	Description string
	Status      string
}

func parseICS(t *testing.T, raw string) []icsEvent {
	t.Helper()
	assertICSWire(t, raw)
	unfolded := strings.ReplaceAll(raw, "\r\n ", "")
	unfolded = strings.ReplaceAll(unfolded, "\r\n\t", "")
	lines := strings.Split(strings.TrimSuffix(unfolded, "\r\n"), "\r\n")
	if len(lines) < 2 || lines[0] != "BEGIN:VCALENDAR" || lines[len(lines)-1] != "END:VCALENDAR" {
		t.Fatalf("calendar envelope = %q", raw)
	}
	var (
		events []icsEvent
		cur    map[string]string
	)
	for _, line := range lines {
		switch line {
		case "BEGIN:VEVENT":
			cur = map[string]string{}
		case "END:VEVENT":
			if cur == nil {
				t.Fatalf("END:VEVENT without BEGIN:\n%s", raw)
			}
			events = append(events, icsEvent{
				UID:         unescapeICS(cur["UID"]),
				Stamp:       cur["DTSTAMP"],
				Start:       cur["DTSTART"],
				End:         cur["DTEND"],
				Summary:     unescapeICS(cur["SUMMARY"]),
				Description: unescapeICS(cur["DESCRIPTION"]),
				Status:      cur["STATUS"],
			})
			cur = nil
		default:
			if cur == nil {
				continue
			}
			name, value, ok := strings.Cut(line, ":")
			if !ok {
				t.Fatalf("property without a colon: %q", line)
			}
			cur[name] = value
		}
	}
	if cur != nil {
		t.Fatal("VEVENT was not closed")
	}
	for _, ev := range events {
		if ev.UID == "" || ev.Stamp == "" || ev.Start == "" || ev.End == "" || ev.Summary == "" || ev.Description == "" || ev.Status == "" {
			t.Fatalf("event is missing a property: %+v", ev)
		}
		if _, err := time.Parse("20060102T150405Z", ev.Stamp); err != nil {
			t.Fatalf("DTSTAMP %q: %v", ev.Stamp, err)
		}
	}
	return events
}

func assertICSWire(t *testing.T, raw string) {
	t.Helper()
	if strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\n") {
		t.Fatalf("calendar has a bare LF:\n%s", raw)
	}
	if !strings.HasSuffix(raw, "\r\n") {
		t.Fatal("calendar does not end with CRLF")
	}
	if !strings.Contains(raw, "VERSION:2.0") || !strings.Contains(raw, "PRODID:-//netweather//maintenance//EN") {
		t.Fatalf("calendar is missing its header:\n%s", raw)
	}
	for _, line := range icsLines(t, raw) {
		if len(line) > 75 {
			t.Fatalf("line is %d octets: %q", len(line), line)
		}
		if !utf8.ValidString(line) {
			t.Fatalf("line splits a rune: %q", line)
		}
	}
}

func icsLines(t *testing.T, raw string) []string {
	t.Helper()
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("no CRLF in:\n%s", raw)
	}
	return strings.Split(strings.TrimSuffix(raw, "\r\n"), "\r\n")
}

func unescapeICS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i+1])
		}
		i++
	}
	return b.String()
}

func assertICSTime(t *testing.T, raw string, want time.Time) {
	t.Helper()
	got, err := time.Parse("20060102T150405Z", raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	if !got.Equal(want.UTC().Truncate(time.Second)) {
		t.Errorf("time = %s, want %s", got, want.UTC().Truncate(time.Second))
	}
	if !strings.HasSuffix(raw, "Z") {
		t.Errorf("time %q is not UTC", raw)
	}
}
