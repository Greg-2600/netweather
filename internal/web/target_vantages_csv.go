package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/vantagegeo"
)

// targetVantagesCSVSuffix is the vantage-comparison export under the target
// page route. It is a constant rather than a second mux registration so the
// request keeps the session gate already wrapped around /targets/.
const targetVantagesCSVSuffix = "/vantages.csv"

// targetVantagesNotConfiguredNote and targetVantagesUnavailableNote are the
// sentences the target page and the CSV export share when the vantage reader
// is missing or failed, so neither surface invents a second wording.
const (
	targetVantagesNotConfiguredNote = "Vantage comparison is not configured on this instance."
	targetVantagesUnavailableNote   = "Vantage comparison is temporarily unavailable."
)

// targetVantagesCSVHeader is the CSV column contract for a target's vantage
// comparison. Since is RFC 3339 UTC, and measurability reads as ok when the
// store row has no calibration.
var targetVantagesCSVHeader = []string{
	"vantage", "kind", "role", "country", "state", "measurability", "measurability_reason", "since",
}

// handleTargetVantagesCSV writes the vantage rows the target page reads from
// TargetVantages, in the reader's order. It answers 404 for an unknown target
// and 503 when the vantage reader is missing or the read fails, without
// writing a CSV.
func (s *server) handleTargetVantagesCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.Vantages == nil {
		http.Error(w, targetVantagesNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	rows, err := s.deps.Vantages.TargetVantages(r.Context(), t.ID)
	if err != nil {
		s.deps.Logger.Warn("target vantages csv failed",
			"event", "target_vantages_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetVantagesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeTargetVantagesCSV(&buf, rows); err != nil {
		s.deps.Logger.Error("target vantages csv failed",
			"event", "target_vantages_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetVantagesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetVantagesCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetVantagesCSV encodes the vantage rows with encoding/csv. UseCRLF
// and the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. The reader's order is kept. No
// vantage is the header alone.
func writeTargetVantagesCSV(w io.Writer, rows []store.VantageState) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetVantagesCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(targetVantagesCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetVantagesCSVRecord(row store.VantageState) []string {
	measurability := row.Measurability
	if measurability == "" {
		measurability = "ok"
	}
	since := ""
	if !row.Since.IsZero() {
		since = row.Since.UTC().Format(time.RFC3339)
	}
	return []string{
		row.ID,
		row.Kind,
		row.Role,
		vantagegeo.Country(row.ID),
		row.State,
		measurability,
		row.MeasurabilityReason,
		since,
	}
}

// targetVantagesCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetVantagesCSVFilename(id string) string {
	return targetCSVFilename(id, "vantages.csv")
}
