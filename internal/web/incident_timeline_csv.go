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

// incidentTimelineCSVSuffix is the timeline export under the incident page
// route. It is a constant rather than a second mux registration so the request
// keeps the session gate already wrapped around /incidents/.
const incidentTimelineCSVSuffix = "/timeline.csv"

// incidentTimelineCSVHeader is the CSV column contract for the milestones the
// incident page renders. time is the RFC 3339 UTC instant the page puts in the
// <time datetime> attribute, state is the milestone token, and text is the
// same sentence the page shows.
var incidentTimelineCSVHeader = []string{"time", "state", "text"}

// handleIncidentTimelineCSV writes the same timeline milestones the incident
// page renders for one incident, in page order. It answers 404 for an unknown
// incident and 503 when the incident reader is missing or the read fails,
// without writing a CSV.
func (s *server) handleIncidentTimelineCSV(w http.ResponseWriter, r *http.Request, id string) {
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

	inc, _, _, err := s.deps.Incidents.IncidentByID(r.Context(), id)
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

	var buf bytes.Buffer
	if err := writeIncidentTimelineCSV(&buf, incidentTimeline(inc)); err != nil {
		s.deps.Logger.Error("incident timeline csv failed",
			"event", "incident_timeline_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident timeline unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentTimelineCSVFilename(inc.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIncidentTimelineCSV encodes the timeline milestones with encoding/csv.
// UseCRLF and the writer's quote rules are RFC 4180: a field that contains a
// comma, a quote, or a line break is enclosed in double quotes, and an embedded
// quote is doubled. Records are separated by CRLF. The page order is kept. No
// milestone is the header alone.
func writeIncidentTimelineCSV(w io.Writer, rows []incidentTimelineView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), incidentTimelineCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(incidentTimelineRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func incidentTimelineRecord(row incidentTimelineView) []string {
	return []string{row.DateTime, row.State, row.Text}
}

// incidentTimelineCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other incident exports.
func incidentTimelineCSVFilename(id string) string {
	return incidentCSVFilename(id, "timeline.csv")
}
