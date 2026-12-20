package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

// exportBoundaryRecorder records whether the export handler parsed and
// validated the request before calling the streaming exporter, and the exact
// window it passed along.
type exportBoundaryRecorder struct {
	calls int
	from  time.Time
	to    time.Time
	rows  []store.ExportRow
}

func (e *exportBoundaryRecorder) ExportProbes(_ context.Context, from, to time.Time, fn func(store.ExportRow) error) error {
	e.calls++
	e.from, e.to = from, to
	for _, row := range e.rows {
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func TestExportRejectsInvalidQueryBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		query string
	}{
		{"csv equal timestamps", "format=csv&from=2026-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"jsonl equal timestamps", "format=jsonl&from=2026-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"default format equal timestamps", "from=2026-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"csv reversed timestamps", "format=csv&from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"jsonl reversed timestamps", "format=jsonl&from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"default format reversed timestamps", "from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"csv window over 31 days by one second", "format=csv&from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:01Z"},
		{"jsonl window over 31 days by one second", "format=jsonl&from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:01Z"},
		{"default format window over 31 days", "from=2026-01-01T00:00:00Z&to=2026-02-02T00:00:00Z"},
		{"csv malformed from", "format=csv&from=yesterday"},
		{"csv malformed to", "format=csv&to=2026-01-01"},
		{"jsonl malformed from", "format=jsonl&from=not-a-time"},
		{"jsonl malformed to", "format=jsonl&to=2026-01-01T00:00:00"},
		{"malformed month", "format=csv&from=2026-13-01T00:00:00Z"},
		{"unsupported xml", "format=xml"},
		{"unsupported ndjson", "format=ndjson"},
		{"unsupported uppercase csv", "format=CSV"},
		{"unsupported combined format", "format=csv,jsonl"},
		{"repeated csv format", "format=csv&format=csv"},
		{"repeated jsonl format", "format=jsonl&format=jsonl"},
		{"repeated csv then jsonl format", "format=csv&format=jsonl"},
		{"repeated jsonl then csv format", "format=jsonl&format=csv"},
		{"repeated unsupported then csv format", "format=xml&format=csv"},
		{"repeated csv then unsupported format", "format=csv&format=xml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exporter := &exportBoundaryRecorder{rows: exportFixture().rows}
			rec := do(newExportHandler(t, exporter), http.MethodGet,
				"/api/v1/export?"+tc.query, testToken)
			assertJSONError(t, rec, http.StatusBadRequest, api.CodeInvalidArgument)
			if exporter.calls != 0 {
				t.Fatalf("exporter calls = %d, want 0 for an invalid request", exporter.calls)
			}
		})
	}
}

func TestExportAcceptsQueryBoundaries(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) // exactly 31 days
	window := "from=" + from.Format(time.RFC3339) + "&to=" + to.Format(time.RFC3339)

	cases := []struct {
		name        string
		query       string
		wantContent string
	}{
		{"csv exact 31-day window", "format=csv&" + window, "text/csv"},
		{"jsonl exact 31-day window", "format=jsonl&" + window, "application/x-ndjson"},
		{"default format exact 31-day window", window, "text/csv"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exporter := &exportBoundaryRecorder{rows: exportFixture().rows}
			rec := do(newExportHandler(t, exporter), http.MethodGet,
				"/api/v1/export?"+tc.query, testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if exporter.calls != 1 {
				t.Fatalf("exporter calls = %d, want 1", exporter.calls)
			}
			if !exporter.from.Equal(from) || !exporter.to.Equal(to) {
				t.Fatalf("exporter window = %s..%s, want %s..%s",
					exporter.from.Format(time.RFC3339), exporter.to.Format(time.RFC3339),
					from.Format(time.RFC3339), to.Format(time.RFC3339))
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tc.wantContent) {
				t.Fatalf("Content-Type = %q, want prefix %q", ct, tc.wantContent)
			}
			if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
				t.Fatalf("Content-Disposition = %q, want attachment", cd)
			}
		})
	}
}

func TestExportDefaultBounds(t *testing.T) {
	t.Parallel()

	explicitFrom := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	explicitTo := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)

	cases := []struct {
		name        string
		query       string
		wantFrom    time.Time
		wantTo      time.Time
		wantDay     bool
		wantContent string
	}{
		{
			name:        "csv omitted bounds and format",
			wantDay:     true,
			wantContent: "text/csv",
		},
		{
			name:        "csv omitted bounds explicit format",
			query:       "format=csv",
			wantDay:     true,
			wantContent: "text/csv",
		},
		{
			name:        "jsonl omitted bounds",
			query:       "format=jsonl",
			wantDay:     true,
			wantContent: "application/x-ndjson",
		},
		{
			name:        "csv omitted from with explicit to",
			query:       "format=csv&to=" + explicitTo.Format(time.RFC3339),
			wantTo:      explicitTo,
			wantContent: "text/csv",
		},
		{
			name:        "jsonl omitted from with explicit to",
			query:       "format=jsonl&to=" + explicitTo.Format(time.RFC3339),
			wantTo:      explicitTo,
			wantContent: "application/x-ndjson",
		},
		{
			name:        "csv explicit from with omitted to",
			query:       "format=csv&from=" + explicitFrom.Format(time.RFC3339),
			wantFrom:    explicitFrom,
			wantContent: "text/csv",
		},
		{
			name:        "jsonl explicit from with omitted to",
			query:       "format=jsonl&from=" + explicitFrom.Format(time.RFC3339),
			wantFrom:    explicitFrom,
			wantContent: "application/x-ndjson",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exporter := &exportBoundaryRecorder{}
			before := time.Now().UTC()
			rec := do(newExportHandler(t, exporter), http.MethodGet,
				"/api/v1/export?"+tc.query, testToken)
			after := time.Now().UTC()

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if exporter.calls != 1 {
				t.Fatalf("exporter calls = %d, want 1", exporter.calls)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tc.wantContent) {
				t.Fatalf("Content-Type = %q, want prefix %q", ct, tc.wantContent)
			}

			if tc.wantFrom.IsZero() {
				lower, upper := before.Add(-24*time.Hour), after.Add(-24*time.Hour)
				if exporter.from.Before(lower) || exporter.from.After(upper) {
					t.Fatalf("default from = %s, want within [%s, %s]",
						exporter.from.Format(time.RFC3339), lower.Format(time.RFC3339), upper.Format(time.RFC3339))
				}
			} else if !exporter.from.Equal(tc.wantFrom) {
				t.Fatalf("from = %s, want explicit %s",
					exporter.from.Format(time.RFC3339), tc.wantFrom.Format(time.RFC3339))
			}

			if tc.wantTo.IsZero() {
				if exporter.to.Before(before) || exporter.to.After(after) {
					t.Fatalf("default to = %s, want within [%s, %s]",
						exporter.to.Format(time.RFC3339), before.Format(time.RFC3339), after.Format(time.RFC3339))
				}
			} else if !exporter.to.Equal(tc.wantTo) {
				t.Fatalf("to = %s, want explicit %s",
					exporter.to.Format(time.RFC3339), tc.wantTo.Format(time.RFC3339))
			}

			if !exporter.from.Before(exporter.to) {
				t.Fatalf("exporter window %s..%s is not increasing",
					exporter.from.Format(time.RFC3339), exporter.to.Format(time.RFC3339))
			}
			if tc.wantDay && exporter.to.Sub(exporter.from) != 24*time.Hour {
				t.Fatalf("default window = %s, want exactly 24h", exporter.to.Sub(exporter.from))
			}
		})
	}
}
