package web

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// incidentProbesCSVSuffix is the archived-probes export under the incident
// page route. It is a constant rather than a second mux registration so the
// request keeps the session gate already wrapped around /incidents/.
const incidentProbesCSVSuffix = "/probes.csv"

// incidentArchiveProbeLimit is the same 40-row cap the incident page reads.
// The page and the export share the constant so one cannot broaden while the
// other stays bounded.
const incidentArchiveProbeLimit = 40

// incidentProbesNotConfiguredNote and incidentProbesUnavailableNote are the
// sentences the incident page and the CSV export use when the archive is
// missing or failed, so neither surface invents a second wording.
const (
	incidentProbesNotConfiguredNote = "The probe archive is not configured on this instance."
	incidentProbesUnavailableNote   = "Archived probes are temporarily unavailable."
)

// handleIncidentProbesCSV writes the archived probes the incident page reads
// for one incident, oldest first and capped at the same 40 rows. It answers
// 404 for an unknown incident and 503 when the log or archive reader is
// missing or the read fails, without writing a CSV.
func (s *server) handleIncidentProbesCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.IncidentProbes == nil {
		http.Error(w, incidentProbesNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	rows, err := s.deps.IncidentProbes.IncidentProbes(r.Context(), inc.ID, incidentArchiveProbeLimit)
	if err != nil {
		s.deps.Logger.Warn("incident probes csv failed",
			"event", "incident_probes_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, incidentProbesUnavailableNote, http.StatusServiceUnavailable)
		return
	}
	if len(rows) > incidentArchiveProbeLimit {
		rows = rows[:incidentArchiveProbeLimit]
	}

	var buf bytes.Buffer
	if err := writeProbeRowsCSV(&buf, rows); err != nil {
		s.deps.Logger.Error("incident probes csv failed",
			"event", "incident_probes_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, incidentProbesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentProbesCSVFilename(inc.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// incidentProbesCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other incident and target exports.
func incidentProbesCSVFilename(id string) string {
	return incidentCSVFilename(id, "probes.csv")
}
