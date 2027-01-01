package web_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Greg-2600/netweather/internal/store"
)

// icsClockReader answers the calendar query and records the instant the
// server injected, so a test can pin windows and selections to that single
// clock value instead of racing the wall clock. The list method is counted
// separately: the calendar path must never fall back to it.
type icsClockReader struct {
	rows      func(now time.Time) []store.MaintenanceWindow
	now       time.Time
	limit     int
	calls     int
	listCalls int
}

func (r *icsClockReader) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	r.listCalls++
	return nil, nil
}

func (r *icsClockReader) MaintenanceCalendar(_ context.Context, now time.Time, limit int) ([]store.MaintenanceWindow, error) {
	r.calls++
	r.now = now
	r.limit = limit
	return r.rows(now), nil
}

// TestICSCalendarCounts covers zero, one, and many incidents end to end: the
// envelope, the event count, and the newest-start-first order, with every
// window pinned to the instant the server injected.
func TestICSCalendarCounts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		count int
	}{
		{name: "zero incidents", count: 0},
		{name: "one incident", count: 1},
		{name: "many incidents", count: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
				out := make([]store.MaintenanceWindow, 0, tc.count)
				for i := 0; i < tc.count; i++ {
					start := now.Add(time.Duration(i+1) * time.Hour)
					out = append(out, store.MaintenanceWindow{
						ID: int64(i + 1), Components: "dns", Reason: fmt.Sprintf("w-%d", i+1),
						StartsAt: start, EndsAt: start.Add(30 * time.Minute),
					})
				}
				return out
			}}
			ts := newICSServer(t, "", reader)
			client, _ := newClient(t)
			resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
			}
			events := parseICS(t, raw)
			if len(events) != tc.count {
				t.Fatalf("events = %d, want %d\n%s", len(events), tc.count, raw)
			}
			if tc.count == 0 {
				if strings.Contains(raw, "BEGIN:VEVENT") {
					t.Fatalf("zero-incident calendar carries an event:\n%s", raw)
				}
				return
			}
			// Newest start first, and each DTSTART is the exact injected
			// instant rendered in UTC.
			for i, ev := range events {
				want := reader.now.Add(time.Duration(tc.count-i) * time.Hour).Format("20060102T150405Z")
				if ev.Start != want {
					t.Errorf("event %d DTSTART = %q, want %q", i, ev.Start, want)
				}
				if ev.UID != fmt.Sprintf("tag:netweather,2026:maintenance:%d", tc.count-i) {
					t.Errorf("event %d UID = %q", i, ev.UID)
				}
			}
			if reader.calls != 1 || reader.listCalls != 0 || reader.limit != 100 {
				t.Fatalf("calendar calls = %d, list calls = %d, limit = %d", reader.calls, reader.listCalls, reader.limit)
			}
		})
	}
}

// TestICSEscapeMatrix drives every character class escapeICSText handles
// through the handler and checks both the wire form and the round trip.
func TestICSEscapeMatrix(t *testing.T) {
	t.Parallel()

	// Comma, semicolon, backslash, newline, CR, NUL, SOH, DEL and TAB all
	// appear; the control characters and the CR must leave no trace.
	reason := "a,b;c\\d\ne\r\rf\x00\x01g\x7fh\ti"
	components := "dns, cdn;edge\\path"
	reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
		start := now.Add(24 * time.Hour).Truncate(time.Second)
		return []store.MaintenanceWindow{{
			ID: 42, Components: components, Reason: reason,
			StartsAt: start, EndsAt: start.Add(2 * time.Hour),
		}}
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}

	// The wire form: comma, semicolon and backslash escaped, the newline as
	// the two-character \n, and the CR and controls simply gone.
	const wantSummaryLine = `SUMMARY:a\,b\;c\\d\nefghi`
	if !strings.Contains(raw, wantSummaryLine) {
		t.Fatalf("missing %q in:\n%s", wantSummaryLine, raw)
	}
	const wantDescLine = `DESCRIPTION:Affected: dns\, cdn\;edge\\path`
	if !strings.Contains(raw, wantDescLine) {
		t.Fatalf("missing %q in:\n%s", wantDescLine, raw)
	}
	const wantUIDLine = `UID:tag:netweather\,2026:maintenance:42`
	if !strings.Contains(raw, wantUIDLine) {
		t.Fatalf("missing %q in:\n%s", wantUIDLine, raw)
	}
	// No control character survives, and every CR is part of a CRLF fold or
	// line ending, never a stray carriage return from the source text.
	for _, bad := range []string{"\x00", "\x01", "\x7f", "\t"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("calendar kept %q:\n%q", bad, raw)
		}
	}
	if strings.Count(raw, "\r") != strings.Count(raw, "\r\n") {
		t.Fatalf("calendar has a stray CR:\n%q", raw)
	}

	// The round trip through the parser restores the text minus the dropped
	// characters: the CR, NUL, SOH, DEL and TAB are gone, the newline is kept.
	events := parseICS(t, raw)
	if len(events) != 1 {
		t.Fatalf("events = %d\n%s", len(events), raw)
	}
	if got, want := events[0].Summary, "a,b;c\\d\nefghi"; got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	if got, want := events[0].Description, "Affected: "+components; got != want {
		t.Fatalf("description = %q, want %q", got, want)
	}
	if got, want := events[0].UID, "tag:netweather,2026:maintenance:42"; got != want {
		t.Fatalf("UID = %q, want %q", got, want)
	}
}

// foldedSegmentGroups returns every physical line group that makes up a
// logical content line with the given prefix: the line itself plus each
// following continuation that begins with a single space.
func foldedSegmentGroups(t *testing.T, raw, prefix string) [][]string {
	t.Helper()
	lines := icsLines(t, raw)
	var out [][]string
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], prefix) {
			continue
		}
		group := []string{lines[i]}
		for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], " "); j++ {
			if strings.HasPrefix(lines[j], "  ") {
				t.Fatalf("continuation has more than one leading space: %q", lines[j])
			}
			group = append(group, lines[j])
			i = j
		}
		out = append(out, group)
	}
	if len(out) == 0 {
		t.Fatalf("no line with prefix %q in:\n%s", prefix, raw)
	}
	return out
}

// unfoldICS rejoins folded physical lines into the logical content line.
func unfoldICS(segments []string) string {
	out := segments[0]
	for _, seg := range segments[1:] {
		out += seg[1:] // drop the single leading space
	}
	return out
}

// TestICSFoldOctetBoundaries pins the fold geometry: the first segment fills
// exactly 75 octets, continuations carry one leading space within the same
// limit, no rune is ever split, and unfolding restores the original text.
func TestICSFoldOctetBoundaries(t *testing.T) {
	t.Parallel()

	exact := strings.Repeat("a", 67)      // SUMMARY: + 67 = 75 octets, no fold
	over := strings.Repeat("b", 68)       // one octet over forces one continuation
	multi := strings.Repeat("c", 143)     // 151 octets: 75 + 74 + 2
	runs := strings.Repeat("日", 30)       // 90 octets: fold trims to rune boundaries
	components := strings.Repeat("x", 80) // long DESCRIPTION folds too

	reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
		return []store.MaintenanceWindow{
			{ID: 1, Components: "dns", Reason: exact, StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour)},
			{ID: 2, Components: "dns", Reason: over, StartsAt: now.Add(3 * time.Hour), EndsAt: now.Add(4 * time.Hour)},
			{ID: 3, Components: "dns", Reason: multi, StartsAt: now.Add(5 * time.Hour), EndsAt: now.Add(6 * time.Hour)},
			{ID: 4, Components: "cdn", Reason: runs, StartsAt: now.Add(7 * time.Hour), EndsAt: now.Add(8 * time.Hour)},
			{ID: 5, Components: components, Reason: "long components", StartsAt: now.Add(9 * time.Hour), EndsAt: now.Add(10 * time.Hour)},
		}
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}

	bySummary := map[string]icsEvent{}
	events := parseICS(t, raw)
	if len(events) != 5 {
		t.Fatalf("events = %d\n%s", len(events), raw)
	}
	for _, ev := range events {
		bySummary[ev.Summary] = ev
	}
	summaryGroups := foldedSegmentGroups(t, raw, "SUMMARY:")
	descGroups := foldedSegmentGroups(t, raw, "DESCRIPTION:")

	// Each case: the value, the property prefix, and the exact octet layout
	// of every physical line. SUMMARY: is 8 octets and DESCRIPTION: is 12
	// with a 10-octet "Affected: " value prefix, so the value fills what is
	// left of the 75-octet limit.
	cases := []struct {
		name     string
		prefix   string
		value    string
		segments []int // octet counts per physical line
	}{
		{name: "exact line", prefix: "SUMMARY:", value: exact, segments: []int{75}},
		{name: "one octet over", prefix: "SUMMARY:", value: over, segments: []int{75, 2}},
		{name: "three lines", prefix: "SUMMARY:", value: multi, segments: []int{75, 75, 3}},
		// 日 is 3 octets; 75 minus the 8-octet prefix leaves 67, so the fold
		// trims back to 74 octets (22 whole runes) and continues with the rest.
		{name: "rune run", prefix: "SUMMARY:", value: runs, segments: []int{74, 25}},
		{name: "description", prefix: "DESCRIPTION:", value: "Affected: " + components, segments: []int{75, 28}},
	}
	for _, tc := range cases {
		var groups [][]string
		if tc.prefix == "SUMMARY:" {
			groups = summaryGroups
		} else {
			groups = descGroups
		}
		var got []string
		for _, group := range groups {
			if unfoldICS(group) == tc.prefix+tc.value {
				got = group
				break
			}
		}
		if got == nil {
			t.Fatalf("%s: no %q line unfolds to %q", tc.name, tc.prefix, tc.value)
		}
		if len(got) != len(tc.segments) {
			t.Fatalf("%s folded into %d lines, want %d:\n%q", tc.name, len(got), len(tc.segments), got)
		}
		for i, seg := range got {
			if len(seg) != tc.segments[i] {
				t.Errorf("%s segment %d is %d octets, want %d: %q", tc.name, i, len(seg), tc.segments[i], seg)
			}
		}
	}

	// The rune run: the first segment stops on a rune boundary (74 octets,
	// never mid-rune) and the continuation carries the remaining 8 runes.
	for _, group := range summaryGroups {
		if unfoldICS(group) == "SUMMARY:"+runs && len(group) == 2 {
			if len(group[0]) != 74 || !utf8.ValidString(group[0]) {
				t.Fatalf("rune run first segment = %q", group[0])
			}
		}
	}

	// Round trip: unfolding every folded property restores the original text.
	if bySummary[exact].Summary != exact || bySummary[over].Summary != over {
		t.Fatalf("ASCII summaries did not round trip: %q %q", bySummary[exact].Summary, bySummary[over].Summary)
	}
	if bySummary[multi].Summary != multi || bySummary[runs].Summary != runs {
		t.Fatal("long summaries did not round trip")
	}
	if bySummary["long components"].Description != "Affected: "+components {
		t.Fatalf("description did not round trip: %q", bySummary["long components"].Description)
	}
}

// TestICSFixedClockAndTimezones pins the calendar to the injected clock: the
// reader receives the server's single UTC instant, every DTSTAMP is that
// instant, and windows declared in non-UTC zones publish the UTC instant,
// never the local wall clock.
func TestICSFixedClockAndTimezones(t *testing.T) {
	t.Parallel()

	est := time.FixedZone("EST", -5*3600)
	chatham := time.FixedZone("+1345", 13*3600+45*60)
	reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
		// The instants are fixed relative to the injected clock; their zone
		// offsets make the local wall clock differ from UTC, including across
		// a date line for the +13:45 window.
		startEST := now.Add(26 * time.Hour).In(est)
		startChatham := now.Add(50 * time.Hour).In(chatham)
		return []store.MaintenanceWindow{
			{ID: 1, Components: "dns", Reason: "est window", StartsAt: startEST, EndsAt: startEST.Add(2 * time.Hour)},
			{ID: 2, Components: "cdn", Reason: "chatham window", StartsAt: startChatham, EndsAt: startChatham.Add(90 * time.Minute)},
		}
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}

	if reader.now.IsZero() {
		t.Fatal("the reader never received the server clock")
	}
	if reader.now.Location() != time.UTC {
		t.Fatalf("injected clock location = %v, want UTC", reader.now.Location())
	}
	stamp := reader.now.Format("20060102T150405Z")
	events := parseICS(t, raw)
	if len(events) != 2 {
		t.Fatalf("events = %d\n%s", len(events), raw)
	}
	byReason := map[string]icsEvent{}
	for _, ev := range events {
		// One instant drives selection, the store query and the stamp.
		if ev.Stamp != stamp {
			t.Fatalf("DTSTAMP = %q, want the injected clock %q", ev.Stamp, stamp)
		}
		if !strings.HasSuffix(ev.Start, "Z") || !strings.HasSuffix(ev.End, "Z") {
			t.Fatalf("times are not UTC: %q %q", ev.Start, ev.End)
		}
		byReason[ev.Summary] = ev
	}

	// The EST window: the wall clock is five hours behind UTC, so a renderer
	// that formatted in the window's own zone would publish a different time.
	estEvent := byReason["est window"]
	assertICSTime(t, estEvent.Start, reader.now.Add(26*time.Hour))
	assertICSTime(t, estEvent.End, reader.now.Add(28*time.Hour))
	// The +13:45 window crosses the date line against UTC for part of the day.
	chathamEvent := byReason["chatham window"]
	assertICSTime(t, chathamEvent.Start, reader.now.Add(50*time.Hour))
	assertICSTime(t, chathamEvent.End, reader.now.Add(50*time.Hour+90*time.Minute))
}

// TestICSSelectionUsesInjectedClock pins the selection boundaries to the one
// injected instant: the end instant is exclusive, the completed cutoff is
// inclusive, and both compare at Unix-second resolution.
func TestICSSelectionUsesInjectedClock(t *testing.T) {
	t.Parallel()

	reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
		cutoff := now.Add(-30 * 24 * time.Hour)
		return []store.MaintenanceWindow{
			// Ends exactly at the injected clock: the end is exclusive.
			{ID: 1, Components: "dns", Reason: "ends-at-now", StartsAt: now.Add(-2 * time.Hour), EndsAt: now},
			// Ends one second later: still active.
			{ID: 2, Components: "dns", Reason: "ends-after-now", StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(time.Second)},
			// Completed exactly at the 30-day cutoff: still on the calendar.
			{ID: 3, Components: "dns", Reason: "completed-at-cutoff", StartsAt: now.Add(-40 * 24 * time.Hour), EndsAt: now.Add(-39 * 24 * time.Hour), CompletedAt: cutoff},
			// Completed one second before the cutoff: gone.
			{ID: 4, Components: "dns", Reason: "completed-before-cutoff", StartsAt: now.Add(-40 * 24 * time.Hour), EndsAt: now.Add(-39 * 24 * time.Hour), CompletedAt: cutoff.Add(-time.Second)},
			// Plain upcoming window.
			{ID: 5, Components: "dns", Reason: "upcoming", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour)},
		}
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	got := map[string]icsEvent{}
	for _, ev := range parseICS(t, raw) {
		got[ev.Summary] = ev
	}
	for _, gone := range []string{"ends-at-now", "completed-before-cutoff"} {
		if _, ok := got[gone]; ok {
			t.Errorf("feed included %s", gone)
		}
	}
	for _, kept := range []string{"ends-after-now", "completed-at-cutoff", "upcoming"} {
		if _, ok := got[kept]; !ok {
			t.Errorf("feed missing %s", kept)
		}
	}
	if got["completed-at-cutoff"].Status != "COMPLETED" || got["upcoming"].Status != "CONFIRMED" {
		t.Fatalf("statuses = %q %q", got["completed-at-cutoff"].Status, got["upcoming"].Status)
	}
}

// TestICSFeedHeaders checks the success response carries the calendar content
// type and the same content security policy as the incident pages.
func TestICSFeedHeaders(t *testing.T) {
	t.Parallel()

	reader := &icsClockReader{rows: func(now time.Time) []store.MaintenanceWindow {
		start := now.Add(24 * time.Hour).Truncate(time.Second)
		return []store.MaintenanceWindow{{
			ID: 1, Components: "dns", Reason: "header check",
			StartsAt: start, EndsAt: start.Add(time.Hour),
		}}
	}}
	ts := newICSServer(t, "", reader)
	client, _ := newClient(t)
	resp, raw := getWithAccept(t, client, ts.URL+"/maintenance.ics", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	assertICSContentType(t, resp)
	const wantCSP = "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if got := resp.Header.Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("Content-Security-Policy = %q, want %q", got, wantCSP)
	}
}
