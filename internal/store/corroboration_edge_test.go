package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// openCorroborationDB opens the store's SQLite file directly so a test can
// count rows and insert raw rows (for example one with SQL NULL columns) that
// the public upsert path cannot produce.
func openCorroborationDB(t *testing.T, path string) *sql.DB {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

// countExternalEvents returns the number of rows in external_event.
func countExternalEvents(t *testing.T, db *sql.DB) int {
	t.Helper()

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM external_event`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// insertRawExternalEvent writes one external_event row with the nullable
// columns left as SQL NULL, which UpsertExternalEvents never produces.
func insertRawExternalEvent(t *testing.T, db *sql.DB, externalID string, startedAt time.Time) {
	t.Helper()

	_, err := db.Exec(`
		INSERT INTO external_event (feed, external_id, kind, started_at, observed_at, payload)
		VALUES ('ioda', ?, 'outage', ?, ?, '')`,
		externalID, startedAt.UnixMilli(), startedAt.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
}

// eventIDs returns the external ids in result order, for compact assertions.
func eventIDs(events []store.ExternalEvent) []string {
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ExternalID)
	}
	return ids
}

// TestCorroborationEmptyStoreAndMissingRowsIsQuiet covers the empty-input and
// missing-row edges: a fresh store, an empty upsert batch, and incidents whose
// scope matches nothing all return empty results rather than errors.
func TestCorroborationEmptyStoreAndMissingRowsIsQuiet(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// An empty upsert batch is a no-op and must not fail.
	if err := s.UpsertExternalEvents(ctx, nil); err != nil {
		t.Fatalf("nil batch: %v", err)
	}
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{}); err != nil {
		t.Fatalf("empty batch: %v", err)
	}

	// Every reader answers an empty table with an empty list, including a
	// fully zero incident (degenerate window) and scopes nothing can match.
	for _, tc := range []struct {
		name string
		call func() ([]store.ExternalEvent, error)
	}{
		{"corroboration-country", func() ([]store.ExternalEvent, error) {
			return s.Corroboration(ctx, store.Incident{
				OpenedAt: now, Scope: "country", ScopeValue: "IR",
			}, now, 10)
		}},
		{"corroboration-asn", func() ([]store.ExternalEvent, error) {
			return s.Corroboration(ctx, store.Incident{
				OpenedAt: now, Scope: "asn", ScopeValue: "64500",
			}, now, 10)
		}},
		{"corroboration-zero-incident", func() ([]store.ExternalEvent, error) {
			return s.Corroboration(ctx, store.Incident{}, now, 10)
		}},
		{"scope-country", func() ([]store.ExternalEvent, error) {
			return s.ScopeCorroboration(ctx, "IR", 0, now.Add(-24*time.Hour), 10)
		}},
		{"scope-asn", func() ([]store.ExternalEvent, error) {
			return s.ScopeCorroboration(ctx, "", 64500, now.Add(-24*time.Hour), 10)
		}},
		{"provider", func() ([]store.ExternalEvent, error) {
			return s.ProviderCorroboration(ctx, "https://status.example.com", now.Add(-24*time.Hour), 10)
		}},
	} {
		got, err := tc.call()
		if err != nil {
			t.Fatalf("%s on empty store: %v", tc.name, err)
		}
		if len(got) != 0 {
			t.Fatalf("%s on empty store = %+v, want empty", tc.name, got)
		}
	}
}

// TestCorroborationWindowBoundaries pins the exact window arithmetic of
// Corroboration: started_at < end is strict, ended_at >= start is inclusive,
// and an event that never ended corroborates even when it predates the window.
func TestCorroborationWindowBoundaries(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	now := opened.Add(30 * time.Minute)
	start := opened.Add(-2 * time.Hour)

	events := []store.ExternalEvent{
		// Starts exactly at end: excluded, started_at < end is strict.
		{
			Feed: "ioda", ExternalID: "at-end", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: now, ObservedAt: now,
		},
		// Starts one millisecond before end: included.
		{
			Feed: "ioda", ExternalID: "before-end", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: now.Add(-time.Millisecond), ObservedAt: now,
		},
		// Ends exactly at start: included, ended_at >= start.
		{
			Feed: "ioda", ExternalID: "ends-at-start", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: start.Add(-time.Hour), EndedAt: start, ObservedAt: now,
		},
		// Ends one millisecond before start: excluded.
		{
			Feed: "ioda", ExternalID: "ended-before-start", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: start.Add(-2 * time.Hour),
			EndedAt: start.Add(-time.Millisecond), ObservedAt: now,
		},
		// Never ended and far older than the window: still corroborating.
		{
			Feed: "ioda", ExternalID: "ongoing", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: opened.Add(-48 * time.Hour), ObservedAt: now,
		},
	}
	if err := s.UpsertExternalEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	got, err := s.Corroboration(ctx, store.Incident{
		OpenedAt: opened, Scope: "country", ScopeValue: "IR",
	}, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"before-end", "ends-at-start", "ongoing"}
	if ids := eventIDs(got); len(ids) != len(want) ||
		ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("window edges = %v, want %v in started_at DESC order", ids, want)
	}
	for _, e := range got {
		if e.ExternalID == "ongoing" && !e.EndedAt.IsZero() {
			t.Fatalf("ongoing event gained an end: %+v", e)
		}
	}
}

// TestCorroborationClosedAndDegenerateWindows covers incidents whose close
// time ends the window early, and the degenerate cases where end does not
// come after start (a close before the open, or an incident opened in the
// future), which must widen the window forward instead of inverting it.
func TestCorroborationClosedAndDegenerateWindows(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Each subcase uses its own country so the shared store's events cannot
	// leak across the three window shapes.

	// A closed incident ends at closed_at even though now is later.
	closed := store.Incident{
		ID: "inc-closed", OpenedAt: base, ClosedAt: base.Add(10 * time.Minute),
		Scope: "country", ScopeValue: "IR",
	}
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "ioda", ExternalID: "inside", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: base.Add(5 * time.Minute), ObservedAt: base,
		},
		{
			Feed: "ioda", ExternalID: "after-close", Kind: "outage", Severity: 1.0,
			Country: "IR", StartedAt: base.Add(20 * time.Minute), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Corroboration(ctx, closed, base.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "inside" {
		t.Fatalf("closed window = %v, want only the event inside the window", ids)
	}

	// Degenerate: closed before it opened (clock skew). The window flips
	// forward to [open-2h, open) instead of matching nothing.
	skewed := store.Incident{
		ID: "inc-skewed", OpenedAt: base, ClosedAt: base.Add(-3 * time.Hour),
		Scope: "country", ScopeValue: "DE",
	}
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "ioda", ExternalID: "skew-inside", Kind: "outage", Severity: 0.9,
			Country: "DE", StartedAt: base.Add(-time.Hour), ObservedAt: base,
		},
		{
			Feed: "ioda", ExternalID: "skew-after", Kind: "outage", Severity: 1.0,
			Country: "DE", StartedAt: base.Add(time.Hour), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Corroboration(ctx, skewed, base.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "skew-inside" {
		t.Fatalf("degenerate window = %v, want only skew-inside", ids)
	}

	// Degenerate: opened in the future relative to now. Same forward flip.
	future := store.Incident{
		ID: "inc-future", OpenedAt: base.Add(10 * time.Hour),
		Scope: "country", ScopeValue: "FR",
	}
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "ioda", ExternalID: "future-inside", Kind: "outage", Severity: 0.9,
			Country: "FR", StartedAt: base.Add(9 * time.Hour), ObservedAt: base,
		},
		{
			Feed: "ioda", ExternalID: "future-finished-earlier", Kind: "outage", Severity: 1.0,
			Country: "FR", StartedAt: base.Add(time.Hour),
			EndedAt: base.Add(2 * time.Hour), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Corroboration(ctx, future, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "future-inside" {
		t.Fatalf("future window = %v, want only future-inside", ids)
	}
}

// TestCorroborationScopeFilteringEdges covers the scope switch: an unparseable
// or non-positive ASN scope falls back to the window alone, an empty country
// scope matches nothing (the upsert path stores an absent country as SQL
// NULL, and NULL never equals an empty string), and an unknown scope is just
// the window. Results are ordered severity DESC then started_at DESC.
func TestCorroborationScopeFilteringEdges(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "ioda", ExternalID: "ir", Kind: "outage", Severity: 0.5,
			Country: "IR", StartedAt: base.Add(-3 * time.Hour), ObservedAt: base,
		},
		{
			Feed: "radar", ExternalID: "asn", Kind: "hijack", Severity: 0.9,
			ASN: 64500, StartedAt: base.Add(-4 * time.Hour), ObservedAt: base,
		},
		{
			Feed: "ioda", ExternalID: "us", Kind: "outage", Severity: 0.9,
			Country: "US", StartedAt: base.Add(-time.Hour), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// An ASN scope that does not parse, or parses to zero or negative, is not
	// a filter: every in-window event comes back.
	for _, value := range []string{"not-a-number", "0", "-5"} {
		got, err := s.Corroboration(ctx, store.Incident{
			OpenedAt: base, Scope: "asn", ScopeValue: value,
		}, base, 10)
		if err != nil {
			t.Fatalf("asn scope %q: %v", value, err)
		}
		if len(got) != 3 {
			t.Fatalf("asn scope %q = %+v, want all three in-window events", value, got)
		}
	}

	// A parseable positive ASN filters to that ASN only.
	got, err := s.Corroboration(ctx, store.Incident{
		OpenedAt: base, Scope: "asn", ScopeValue: "64500",
	}, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "asn" {
		t.Fatalf("asn 64500 = %v, want only the ASN event", ids)
	}

	// An empty country scope matches nothing: no row can equal ''.
	got, err = s.Corroboration(ctx, store.Incident{
		OpenedAt: base, Scope: "country", ScopeValue: "",
	}, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("empty country scope = %+v, want empty", got)
	}

	// An unknown scope is window-only, ordered severity DESC then newest
	// first: the two 0.9 events lead, us (1h old) before the 4h-old ASN
	// event, then the 0.5 event.
	got, err = s.Corroboration(ctx, store.Incident{
		OpenedAt: base, Scope: "sector", ScopeValue: "airline",
	}, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 3 || ids[0] != "us" || ids[1] != "asn" || ids[2] != "ir" {
		t.Fatalf("ordering = %v, want [us asn ir]", ids)
	}
}

// TestCorroborationLimitBoundaries pins the limit contract: zero or negative
// falls back to the documented default of 20, a limit of one returns exactly
// the top event, and a limit above the row count returns everything.
func TestCorroborationLimitBoundaries(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	events := make([]store.ExternalEvent, 0, 25)
	for i := range 25 {
		// Start each event strictly before now (the window's end), so all 25
		// fall inside the window and only the limit, not the window, decides.
		events = append(events, store.ExternalEvent{
			Feed: "ioda", ExternalID: "ev-" + strconv.Itoa(i),
			Kind: "outage", Severity: float64(i) / 100,
			Country: "IR", StartedAt: base.Add(-time.Duration(i+1) * time.Minute),
			ObservedAt: base,
		})
	}
	if err := s.UpsertExternalEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	inc := store.Incident{OpenedAt: base, Scope: "country", ScopeValue: "IR"}
	for _, tc := range []struct {
		name  string
		limit int
		want  int
	}{
		{"zero-default", 0, 20},
		{"negative-default", -1, 20},
		{"one", 1, 1},
		{"above-count", 100, 25},
	} {
		got, err := s.Corroboration(ctx, inc, base, tc.limit)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got) != tc.want {
			t.Fatalf("%s: len = %d, want %d", tc.name, len(got), tc.want)
		}
		if tc.want > 0 && got[0].ExternalID != events[24].ExternalID {
			t.Fatalf("%s: top = %q, want the highest severity", tc.name, got[0].ExternalID)
		}
	}
}

// TestScopeCorroborationBoundaries pins ScopeCorroboration's edges: no scope
// at all is a nil result without a query, the since cutoff is inclusive at the
// millisecond, a negative ASN behaves like no ASN, and the default limit is 10.
func TestScopeCorroborationBoundaries(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	since := base.Add(-24 * time.Hour)

	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		// Exactly at since: included, started_at >= since.
		{
			Feed: "ioda", ExternalID: "at-since", Kind: "outage", Severity: 0.9,
			Country: "IR", StartedAt: since, ObservedAt: base,
		},
		// One millisecond before since: excluded.
		{
			Feed: "ioda", ExternalID: "before-since", Kind: "outage", Severity: 1.0,
			Country: "IR", StartedAt: since.Add(-time.Millisecond), ObservedAt: base,
		},
		// In window, same country, no ASN (the upsert drops a non-positive
		// ASN, so the row stores SQL NULL).
		{
			Feed: "radar", ExternalID: "ir-plain", Kind: "hijack", Severity: 0.5,
			ASN: -1, Country: "IR", StartedAt: base.Add(-time.Hour), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// No scope at all: nil, and no query is run (the table is untouched).
	got, err := s.ScopeCorroboration(ctx, "", 0, since, 10)
	if err != nil || got != nil {
		t.Fatalf("no scope = %+v, %v", got, err)
	}

	// Country only: at-since and ir-plain, but not before-since.
	got, err = s.ScopeCorroboration(ctx, "IR", 0, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 2 || ids[0] != "at-since" || ids[1] != "ir-plain" {
		t.Fatalf("country scope = %v, want [at-since ir-plain]", ids)
	}

	// A negative ASN argument is treated as "no ASN", so the country filter
	// alone still applies.
	got, err = s.ScopeCorroboration(ctx, "IR", -5, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("negative asn = %+v, want the two IR events", got)
	}

	// ASN only: nothing in this set carries a positive ASN, so the match is
	// empty even though ir-plain is in the window.
	got, err = s.ScopeCorroboration(ctx, "", 64500, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("asn 64500 = %+v, want empty", got)
	}

	// Default limit is 10: seed enough rows and confirm the cap holds.
	more := make([]store.ExternalEvent, 0, 12)
	for i := range 12 {
		more = append(more, store.ExternalEvent{
			Feed: "ioda", ExternalID: "cap-" + strconv.Itoa(i), Kind: "outage",
			Severity: 0.1, Country: "DE",
			StartedAt: base.Add(-time.Duration(i) * time.Minute), ObservedAt: base,
		})
	}
	if err := s.UpsertExternalEvents(ctx, more); err != nil {
		t.Fatal(err)
	}
	got, err = s.ScopeCorroboration(ctx, "DE", 0, since, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("default limit = %d, want 10", len(got))
	}

	// The raw table really holds every row; the cap is in the query, not the
	// storage.
	if n := countExternalEvents(t, openCorroborationDB(t, path)); n != 15 {
		t.Fatalf("stored rows = %d, want 15", n)
	}
}

// TestProviderCorroborationEdges covers ProviderCorroboration's host-prefix
// match: it is a literal prefix (substr, not LIKE), it requires a parseable
// host, a port is part of the key, and the since cutoff is inclusive. Each
// phase uses its own host so the prefix relations stay unambiguous.
func TestProviderCorroborationEdges(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	since := base.Add(-24 * time.Hour)

	// Phase 1: the host is matched literally as a prefix.
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "statuspage", ExternalID: "status.example.com:inc-1", Kind: "statuspage",
			Severity: 0.8, StartedAt: base, ObservedAt: base,
		},
		// A different host must not match.
		{
			Feed: "statuspage", ExternalID: "other.example:inc-2", Kind: "statuspage",
			Severity: 0.9, StartedAt: base, ObservedAt: base,
		},
		// A host that differs in one character must not match: the prefix is
		// compared literally with substr(), never as a LIKE pattern.
		{
			Feed: "statuspage", ExternalID: "statusXexample.com:inc-4", Kind: "statuspage",
			Severity: 1.0, StartedAt: base, ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := s.ProviderCorroboration(ctx, "https://status.example.com", since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "status.example.com:inc-1" {
		t.Fatalf("provider match = %v, want only the declared host's incident", ids)
	}

	// A full summary URL still matches by host.
	got, err = s.ProviderCorroboration(ctx, "https://status.example.com/api/v2/summary.json",
		since, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("normalised URL = %+v, %v", got, err)
	}

	// Surrounding whitespace is trimmed before parsing.
	got, err = s.ProviderCorroboration(ctx, "  https://status.example.com  ", since, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("trimmed URL = %+v, %v", got, err)
	}

	// A URL with no host is a programming error, not an empty result.
	for _, bad := range []string{"", "   ", "not a url", "https://", "/relative/path"} {
		if _, err := s.ProviderCorroboration(ctx, bad, since, 10); err == nil {
			t.Fatalf("status URL %q was accepted", bad)
		}
	}

	// Phase 2: a port is part of the host key. The port-bearing URL matches
	// only the port-bearing incident; the plain-host URL also matches it,
	// because "host:" is a literal prefix of "host:port:...".
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "statuspage", ExternalID: "secure.example.net:8443:inc-3", Kind: "statuspage",
			Severity: 0.7, StartedAt: base, ObservedAt: base,
		},
		{
			Feed: "statuspage", ExternalID: "secure.example.net:inc-9", Kind: "statuspage",
			Severity: 0.9, StartedAt: base, ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ProviderCorroboration(ctx, "https://secure.example.net:8443", since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "secure.example.net:8443:inc-3" {
		t.Fatalf("port match = %v, want only the port-bearing incident", ids)
	}
	got, err = s.ProviderCorroboration(ctx, "https://secure.example.net", since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 2 || ids[0] != "secure.example.net:inc-9" {
		t.Fatalf("plain host = %v, want [inc-9 inc-3] by severity", ids)
	}

	// Phase 3: the since cutoff is inclusive at the millisecond.
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "statuspage", ExternalID: "fresh.example.org:at-since", Kind: "statuspage",
			Severity: 0.5, StartedAt: since, ObservedAt: base,
		},
		{
			Feed: "statuspage", ExternalID: "fresh.example.org:before-since", Kind: "statuspage",
			Severity: 0.5, StartedAt: since.Add(-time.Millisecond), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ProviderCorroboration(ctx, "https://fresh.example.org", since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := eventIDs(got); len(ids) != 1 || ids[0] != "fresh.example.org:at-since" {
		t.Fatalf("since boundary = %v, want only the at-since event", ids)
	}

	// The default limit is 10 and a limit of one returns exactly the top.
	many := make([]store.ExternalEvent, 0, 12)
	for i := range 12 {
		many = append(many, store.ExternalEvent{
			Feed: "statuspage", ExternalID: "limit.example:" + strconv.Itoa(i),
			Kind: "statuspage", Severity: float64(i) / 100,
			StartedAt: base, ObservedAt: base,
		})
	}
	if err := s.UpsertExternalEvents(ctx, many); err != nil {
		t.Fatal(err)
	}
	got, err = s.ProviderCorroboration(ctx, "https://limit.example", since, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 || got[0].ExternalID != "limit.example:11" {
		t.Fatalf("default limit = %d rows, top = %q", len(got), got[0].ExternalID)
	}
	got, err = s.ProviderCorroboration(ctx, "https://limit.example", since, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ExternalID != "limit.example:11" {
		t.Fatalf("limit one = %+v", got)
	}
}

// TestCorroborationDuplicateAndConflictingReports covers re-poll identity:
// the same (feed, external_id) is one row that updates in place rather than a
// new row, so a conflicting re-report overwrites the earlier evidence instead
// of duplicating it, and two feeds reporting the same incident stay separate.
func TestCorroborationDuplicateAndConflictingReports(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	inc := store.Incident{OpenedAt: base, Scope: "country", ScopeValue: "IR"}

	first := store.ExternalEvent{
		Feed: "ioda", ExternalID: "dup", Kind: "outage", Severity: 0.5,
		Country: "IR", StartedAt: base.Add(-time.Hour), ObservedAt: base,
		Payload: "first report",
	}
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{first}); err != nil {
		t.Fatal(err)
	}
	before, err := s.Corroboration(ctx, inc, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 1 {
		t.Fatalf("first report = %+v", before)
	}

	// A conflicting re-poll of the same feed id updates the one row.
	conflict := first
	conflict.Severity = 0.95
	conflict.Kind = "maintenance"
	conflict.Payload = "second report"
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{conflict}); err != nil {
		t.Fatal(err)
	}

	after, err := s.Corroboration(ctx, inc, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 {
		t.Fatalf("after conflict = %d rows, want the single updated row", len(after))
	}
	if after[0].Severity != 0.95 || after[0].Kind != "maintenance" ||
		after[0].Payload != "second report" {
		t.Fatalf("conflict did not overwrite: %+v", after[0])
	}
	if after[0].ID != before[0].ID {
		t.Fatalf("row identity changed: %d -> %d", before[0].ID, after[0].ID)
	}

	// The raw table still holds exactly one row for this feed id.
	if n := countExternalEvents(t, openCorroborationDB(t, path)); n != 1 {
		t.Fatalf("stored rows = %d, want 1", n)
	}

	// A second feed reporting the same incident is a separate row, so both
	// pieces of evidence are visible.
	other := first
	other.Feed = "radar"
	other.Payload = "corroborating feed"
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{other}); err != nil {
		t.Fatal(err)
	}
	both, err := s.Corroboration(ctx, inc, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(both) != 2 {
		t.Fatalf("two feeds = %d rows, want 2", len(both))
	}

	// A re-poll that gives the event an end time before the incident window
	// updates the row in place; the incident then stops corroborating it.
	// Corroboration has no lower bound on started_at, so the exclusion comes
	// from ended_at < start, not from moving started_at.
	moved := conflict
	moved.StartedAt = base.Add(-73 * time.Hour)
	moved.EndedAt = base.Add(-72 * time.Hour)
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{moved}); err != nil {
		t.Fatal(err)
	}
	movedAway, err := s.Corroboration(ctx, inc, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range movedAway {
		if e.Feed == "ioda" {
			t.Fatalf("ioda row still corroborates after ending before the window: %+v", e)
		}
	}
	if len(movedAway) != 1 || movedAway[0].Feed != "radar" {
		t.Fatalf("after move = %+v, want only the radar row", movedAway)
	}
	if n := countExternalEvents(t, openCorroborationDB(t, path)); n != 2 {
		t.Fatalf("stored rows = %d, want 2 (updated in place)", n)
	}
}

// TestCorroborationNullColumnsCoalesceToZero verifies that SQL NULL severity,
// country, asn, and ended_at (rows the upsert path cannot produce but a raw
// insert can) are coalesced to zero values and sort below any positive
// severity, so a partially-populated row never breaks or outranks the board.
func TestCorroborationNullColumnsCoalesceToZero(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	db := openCorroborationDB(t, path)
	insertRawExternalEvent(t, db, "null-row", base.Add(-time.Hour))
	if err := s.UpsertExternalEvents(ctx, []store.ExternalEvent{
		{
			Feed: "ioda", ExternalID: "scored", Kind: "outage", Severity: 0.1,
			Country: "IR", StartedAt: base.Add(-2 * time.Hour), ObservedAt: base,
		},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := s.Corroboration(ctx, store.Incident{OpenedAt: base}, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rows = %+v, want both", got)
	}
	// The positive-severity row leads; the NULL row coalesces to 0 and sorts
	// last, with zero-valued country/asn/end and a non-zero start.
	if got[0].ExternalID != "scored" {
		t.Fatalf("ordering = %q, want the scored row first", got[0].ExternalID)
	}
	null := got[1]
	if null.ExternalID != "null-row" || null.Severity != 0 || null.Country != "" ||
		null.ASN != 0 || !null.EndedAt.IsZero() {
		t.Fatalf("null row not coalesced: %+v", null)
	}
	if null.StartedAt.IsZero() {
		t.Fatal("null row lost its started_at")
	}
}
