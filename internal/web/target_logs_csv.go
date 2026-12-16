package web

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
)

// targetLogsCSVSuffix is the target Why? export under the target page route.
// It is a constant rather than a second mux registration so the request keeps
// the session gate already wrapped around /targets/.
const targetLogsCSVSuffix = "/logs.csv"

// targetWhyLogLimit is the same 50-line cap the target page's Why? panel reads.
// The page and the export share the constant so one cannot broaden while the
// other stays bounded.
const targetWhyLogLimit = 50

// targetWhyUnavailableNote is the sentence the CSV export uses when the ring
// read fails, so an internal error is never written into the response.
const targetWhyUnavailableNote = "The log ring is temporarily unavailable."

// targetWhyCSVHeader is the CSV column contract for the target page's Why?
// lines. time is RFC 3339 UTC and attributes is the page's sorted key=value
// form.
var targetWhyCSVHeader = []string{
	"time", "level", "message", "attributes",
}

// targetWhyRecords reads the same newest-first log-ring slice the target
// page's Why? panel renders: debug or above, lines that name the target host,
// capped at 50. The ring query returns oldest-first, so reverse it once here
// rather than in each caller.
func targetWhyRecords(logs LogDiagnostics, host string) []logging.Record {
	if logs == nil {
		return nil
	}
	records := logs.LogRecords(slog.LevelDebug, host, targetWhyLogLimit)
	if len(records) > targetWhyLogLimit {
		records = records[len(records)-targetWhyLogLimit:]
	}
	out := make([]logging.Record, 0, len(records))
	for i := len(records) - 1; i >= 0; i-- {
		out = append(out, records[i])
	}
	return out
}

// safeTargetWhyRecords turns a panic in the log-ring reader into an error so
// the export can answer 503 instead of dropping the connection.
func safeTargetWhyRecords(logs LogDiagnostics, host string) (records []logging.Record, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("log ring read failed: %v", r)
		}
	}()
	return targetWhyRecords(logs, host), nil
}

// handleTargetLogsCSV writes the newest-first log-ring lines the target page's
// Why? panel reads for the target host, capped at the same 50 lines. It answers
// 404 for an unknown target and 503 when the log ring is not wired or the read
// fails, without writing a CSV.
func (s *server) handleTargetLogsCSV(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}

	t, found, err := s.lookupTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "The target could not be read. The server log has the details for this request.",
			http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}
	if s.deps.Logs == nil {
		http.Error(w, diagnosticsRingNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	records, err := safeTargetWhyRecords(s.deps.Logs, t.Host)
	if err != nil {
		s.deps.Logger.Warn("target logs csv failed",
			"event", "target_logs_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetWhyUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeTargetWhyCSV(&buf, records); err != nil {
		s.deps.Logger.Error("target logs csv failed",
			"event", "target_logs_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetWhyUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetWhyCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetWhyCSV encodes the Why? records with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. No matching line is the header
// alone.
func writeTargetWhyCSV(w io.Writer, records []logging.Record) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetWhyCSVHeader...)); err != nil {
		return err
	}
	for _, rec := range records {
		if err := cw.Write(targetWhyCSVRecord(rec)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetWhyCSVRecord(rec logging.Record) []string {
	return []string{
		rec.Time.UTC().Format(time.RFC3339),
		rec.LevelName,
		rec.Message,
		formatDiagnosticsAttrs(rec.Attrs),
	}
}

// targetWhyCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetWhyCSVFilename(id string) string {
	return targetCSVFilename(id, "logs.csv")
}
