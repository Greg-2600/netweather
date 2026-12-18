package api_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

const exportStatusTrailer = "X-Netweather-Export-Status"

var errExportRead = errors.New("export read failed")

// scriptedExporter drives the handler's failure paths without a database. It
// deliberately ignores ctx, so the callback's own cancellation check is what
// stops production after a client disconnects.
type scriptedExporter struct {
	rows        []store.ExportRow
	errBefore   error
	errAfter    int
	errAfterErr error
	cancelAfter int
	cancel      context.CancelFunc
	calls       int
	callbackErr error
}

func (f *scriptedExporter) ExportProbes(_ context.Context, _, _ time.Time, fn func(store.ExportRow) error) error {
	if f.errBefore != nil {
		return f.errBefore
	}
	for i, row := range f.rows {
		f.calls++
		if err := fn(row); err != nil {
			f.callbackErr = err
			return err
		}
		if f.cancelAfter > 0 && f.calls == f.cancelAfter && f.cancel != nil {
			f.cancel()
		}
		if f.errAfter > 0 && i+1 == f.errAfter {
			return f.errAfterErr
		}
	}
	return nil
}

// failingWriter records a normal response but returns an error once the
// configured number of successful writes has been reached.
type failingWriter struct {
	*httptest.ResponseRecorder
	failAfter int
	writes    int
	err       error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.writes >= w.failAfter {
		return 0, w.err
	}
	w.writes++
	return w.ResponseRecorder.Write(p)
}

func newExportHandlerWithLog(t *testing.T, exporter api.Exporter, logs *bytes.Buffer) http.Handler {
	t.Helper()

	h, err := api.New(
		api.Config{Listen: "127.0.0.1:2600", Token: testToken},
		api.Deps{
			Logger:    slog.New(slog.NewTextHandler(logs, nil)),
			Exporter:  exporter,
			Version:   "test",
			Commit:    "deadbeef",
			StartedAt: time.Now(),
		},
	)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

func serveExportHandler(h http.Handler, w http.ResponseWriter, format, requestID string, ctx context.Context) {
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/export?format="+format+"&from=2026-11-17T00:00:00Z&to=2026-11-18T00:00:00Z", nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Request-Id", requestID)
	h.ServeHTTP(w, req)
}

func exportBodyLines(rec *httptest.ResponseRecorder) []string {
	var lines []string
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func assertExportLog(t *testing.T, logs, requestID string) {
	t.Helper()
	got := logs
	for _, want := range []string{
		"event=export_failed",
		"request_id=" + requestID,
		"error=",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}
}

func TestExportCompleteTrailer(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"csv", "jsonl"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			rec := do(newExportHandler(t, exportFixture()), http.MethodGet,
				"/api/v1/export?format="+format+"&from=2026-11-17T00:00:00Z&to=2026-11-18T00:00:00Z", testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			if got := rec.Result().Trailer.Get(exportStatusTrailer); got != "complete" {
				t.Fatalf("%s trailer = %q, want complete", exportStatusTrailer, got)
			}
		})
	}
}

func TestExportFailureBeforeFirstRow(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"csv", "jsonl"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			exporter := &scriptedExporter{rows: exportFixture().rows, errBefore: errExportRead}
			var logs bytes.Buffer
			h := newExportHandlerWithLog(t, exporter, &logs)
			rec := httptest.NewRecorder()
			serveExportHandler(h, rec, format, "export-before-1", nil)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want committed 200", rec.Code)
			}
			if got := rec.Result().Trailer.Get(exportStatusTrailer); got != "incomplete" {
				t.Fatalf("%s trailer = %q, want incomplete", exportStatusTrailer, got)
			}
			if exporter.calls != 0 {
				t.Fatalf("exporter callbacks = %d, want 0", exporter.calls)
			}
			lines := exportBodyLines(rec)
			wantLines := 1 // the CSV header; JSONL has no header row
			if format == "jsonl" {
				wantLines = 0
			}
			if len(lines) != wantLines {
				t.Fatalf("body lines = %d, want %d:\n%s", len(lines), wantLines, rec.Body)
			}
			assertExportLog(t, logs.String(), "export-before-1")
		})
	}
}

func TestExportFailureAfterFirstRow(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"csv", "jsonl"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			exporter := &scriptedExporter{
				rows:        exportFixture().rows,
				errAfter:    1,
				errAfterErr: errExportRead,
			}
			var logs bytes.Buffer
			h := newExportHandlerWithLog(t, exporter, &logs)
			rec := httptest.NewRecorder()
			serveExportHandler(h, rec, format, "export-after-1", nil)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			if got := rec.Result().Trailer.Get(exportStatusTrailer); got != "incomplete" {
				t.Fatalf("%s trailer = %q, want incomplete", exportStatusTrailer, got)
			}
			if exporter.calls != 1 {
				t.Fatalf("exporter callbacks = %d, want 1", exporter.calls)
			}
			lines := exportBodyLines(rec)
			wantLines := 2 // header + first row for CSV; one row for JSONL
			if format == "jsonl" {
				wantLines = 1
			}
			if len(lines) != wantLines {
				t.Fatalf("body lines = %d, want %d:\n%s", len(lines), wantLines, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "united.com") {
				t.Fatalf("second row was written after the failure:\n%s", rec.Body)
			}
			assertExportLog(t, logs.String(), "export-after-1")
		})
	}
}

func TestExportClientDisconnectStopsRows(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"csv", "jsonl"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			exporter := &scriptedExporter{
				rows:        exportFixture().rows,
				cancelAfter: 1,
				cancel:      cancel,
			}
			var logs bytes.Buffer
			h := newExportHandlerWithLog(t, exporter, &logs)
			rec := httptest.NewRecorder()
			serveExportHandler(h, rec, format, "export-cancel-1", ctx)

			if got := rec.Result().Trailer.Get(exportStatusTrailer); got != "incomplete" {
				t.Fatalf("%s trailer = %q, want incomplete", exportStatusTrailer, got)
			}
			if exporter.calls != 2 {
				t.Fatalf("exporter callbacks = %d, want 2 (first row plus the canceled check)", exporter.calls)
			}
			if !errors.Is(exporter.callbackErr, context.Canceled) {
				t.Fatalf("callback error = %v, want context.Canceled", exporter.callbackErr)
			}
			lines := exportBodyLines(rec)
			wantLines := 2
			if format == "jsonl" {
				wantLines = 1
			}
			if len(lines) != wantLines {
				t.Fatalf("body lines = %d, want %d:\n%s", len(lines), wantLines, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "united.com") {
				t.Fatalf("a row was written after disconnect:\n%s", rec.Body)
			}
			assertExportLog(t, logs.String(), "export-cancel-1")
		})
	}
}

func TestExportWriterErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		format    string
		failAfter int
		wantCalls int
		wantLines int
	}{
		{
			name:      "csv header",
			format:    "csv",
			failAfter: 0,
			wantCalls: 0,
			wantLines: 0,
		},
		{
			name:      "csv after first row",
			format:    "csv",
			failAfter: 2, // header flush and first row flush succeed
			wantCalls: 2,
			wantLines: 2,
		},
		{
			name:      "jsonl first row",
			format:    "jsonl",
			failAfter: 0,
			wantCalls: 1,
			wantLines: 0,
		},
		{
			name:      "jsonl after first row",
			format:    "jsonl",
			failAfter: 1,
			wantCalls: 2,
			wantLines: 1,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exporter := &scriptedExporter{rows: exportFixture().rows}
			var logs bytes.Buffer
			h := newExportHandlerWithLog(t, exporter, &logs)
			rec := httptest.NewRecorder()
			w := &failingWriter{
				ResponseRecorder: rec,
				failAfter:        tc.failAfter,
				err:              errors.New("client write failed"),
			}
			serveExportHandler(h, w, tc.format, "export-writer-1", nil)

			if got := rec.Result().Trailer.Get(exportStatusTrailer); got != "incomplete" {
				t.Fatalf("%s trailer = %q, want incomplete", exportStatusTrailer, got)
			}
			if exporter.calls != tc.wantCalls {
				t.Fatalf("exporter callbacks = %d, want %d", exporter.calls, tc.wantCalls)
			}
			if lines := exportBodyLines(rec); len(lines) != tc.wantLines {
				t.Fatalf("body lines = %d, want %d:\n%s", len(lines), tc.wantLines, rec.Body)
			}
			assertExportLog(t, logs.String(), "export-writer-1")
		})
	}
}

func TestExportStatusTrailerOnTheWire(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		format string
		exp    api.Exporter
		want   string
	}{
		{
			name:   "complete csv",
			format: "csv",
			exp:    exportFixture(),
			want:   "complete",
		},
		{
			name:   "complete jsonl",
			format: "jsonl",
			exp:    exportFixture(),
			want:   "complete",
		},
		{
			name:   "incomplete jsonl before first row",
			format: "jsonl",
			exp:    &scriptedExporter{rows: exportFixture().rows, errBefore: errExportRead},
			want:   "incomplete",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newExportHandler(t, tc.exp)
			ts := httptest.NewServer(h)
			defer ts.Close()

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
				ts.URL+"/api/v1/export?format="+tc.format+"&from=2026-11-17T00:00:00Z&to=2026-11-18T00:00:00Z", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+testToken)
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, readErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			if readErr != nil {
				t.Fatalf("read body: %v", readErr)
			}
			if closeErr != nil {
				t.Fatalf("close body: %v", closeErr)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if got := resp.Trailer.Get(exportStatusTrailer); got != tc.want {
				t.Fatalf("%s trailer = %q, want %q", exportStatusTrailer, got, tc.want)
			}
		})
	}
}
