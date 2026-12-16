package web

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strings"
)

// incidentTargetsCSVSuffix is the affected-targets export under the incident
// page route. It is a constant rather than a second mux registration so the
// request keeps the session gate already wrapped around /incidents/.
const incidentTargetsCSVSuffix = "/targets.csv"

// incidentTargetsCSVHeader is the CSV column contract for the affected targets
// the incident page lists. label is the page's point-lookup label ("Name (host)"
// when the target is readable, the raw id otherwise), and last_up is the
// RFC 3339 UTC instant behind the page's last-seen-up timer, empty when the
// page shows no timer.
var incidentTargetsCSVHeader = []string{"id", "label", "last_up"}

// handleIncidentTargetsCSV writes the affected targets the incident page reads
// for one incident, in the reader's order. It labels each target through the
// same point lookup the page uses. It answers 404 for an unknown incident and
// 503 when the log is missing or the incident cannot be read, without writing
// a CSV.
func (s *server) handleIncidentTargetsCSV(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such incident", http.StatusNotFound)
		return
	}
	if s.deps.Incidents == nil {
		http.Error(w, errIncidentLogNotConfigured.Error(), http.StatusServiceUnavailable)
		return
	}

	inc, _, targets, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "no such incident", http.StatusNotFound)
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident load failed",
			"event", "incident_load_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident unavailable", http.StatusServiceUnavailable)
		return
	}

	rows := s.incidentTargets(r.Context(), targets)

	var buf bytes.Buffer
	if err := writeIncidentTargetsCSV(&buf, rows); err != nil {
		s.deps.Logger.Error("incident targets csv failed",
			"event", "incident_targets_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident targets unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentTargetsCSVFilename(inc.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIncidentTargetsCSV encodes the affected targets with encoding/csv.
// UseCRLF and the writer's quote rules are RFC 4180: a field that contains a
// comma, a quote, or a line break is enclosed in double quotes, and an embedded
// quote is doubled. Records are separated by CRLF. The reader's order is kept.
// No affected target is the header alone.
func writeIncidentTargetsCSV(w io.Writer, rows []incidentTargetView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), incidentTargetsCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(incidentTargetsRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func incidentTargetsRecord(row incidentTargetView) []string {
	lastUp := ""
	if row.LastUp.Known {
		lastUp = row.LastUp.ISO
	}
	return []string{row.ID, row.Label, lastUp}
}

// incidentTargetsCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other incident exports.
func incidentTargetsCSVFilename(id string) string {
	return incidentCSVFilename(id, "targets.csv")
}
