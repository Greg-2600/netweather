package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
)

// diagnosticsRecordsLimit is the same 100-record cap the diagnostics page
// reads. The page and the CSV export share the constant so one cannot broaden
// while the other stays bounded.
const diagnosticsRecordsLimit = 100

// diagnosticsRingNotConfiguredNote is the sentence the diagnostics page and the
// CSV export use when no log ring is wired, so neither surface invents a second
// wording.
const diagnosticsRingNotConfiguredNote = "The log ring is not wired on this instance."

// diagnosticsLogsCSVHeader is the CSV column contract for the retained log
// ring. time is RFC 3339 UTC and attributes is the page's sorted key=value
// form.
var diagnosticsLogsCSVHeader = []string{
	"time", "level", "message", "attributes",
}

// diagnosticsRingRecords reads the same bounded newest-first ring slice the
// diagnostics page renders. The ring query returns oldest-first, so reverse it
// once here rather than in each caller.
func diagnosticsRingRecords(logs LogDiagnostics) []logging.Record {
	if logs == nil {
		return nil
	}
	records := logs.LogRecords(slog.LevelDebug, "", diagnosticsRecordsLimit)
	if len(records) > diagnosticsRecordsLimit {
		records = records[len(records)-diagnosticsRecordsLimit:]
	}
	out := make([]logging.Record, 0, len(records))
	for i := len(records) - 1; i >= 0; i-- {
		out = append(out, records[i])
	}
	return out
}

// formatDiagnosticsAttrs renders attributes in the page's stable key=value
// form, sorted by key and joined with one space.
func formatDiagnosticsAttrs(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+attrs[key])
	}
	return strings.Join(parts, " ")
}

// handleDiagnosticsLogsCSV writes the newest-first log-ring records the
// diagnostics page reads, capped at the same 100 rows at debug or above. It
// shares the diagnostics page's session gate and answers 503 when no log ring
// is configured, without writing a CSV.
func (s *server) handleDiagnosticsLogsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Logs == nil {
		http.Error(w, diagnosticsRingNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	records := diagnosticsRingRecords(s.deps.Logs)

	var buf bytes.Buffer
	if err := writeDiagnosticsLogsCSV(&buf, records); err != nil {
		s.deps.Logger.Error("diagnostics logs csv failed",
			"event", "diagnostics_logs_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "log ring unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="diagnostics-logs.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeDiagnosticsLogsCSV encodes the records with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. An empty ring is the header alone.
func writeDiagnosticsLogsCSV(w io.Writer, records []logging.Record) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), diagnosticsLogsCSVHeader...)); err != nil {
		return err
	}
	for _, rec := range records {
		if err := cw.Write(diagnosticsLogsCSVRecord(rec)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func diagnosticsLogsCSVRecord(rec logging.Record) []string {
	return []string{
		rec.Time.UTC().Format(time.RFC3339),
		rec.LevelName,
		rec.Message,
		formatDiagnosticsAttrs(rec.Attrs),
	}
}
