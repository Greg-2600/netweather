package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// incidentProbesLimit is the same 40-row cap the incident page and its
// probes.csv export use. The endpoint and the page share the bound so one
// cannot broaden while the other stays capped.
const incidentProbesLimit = 40

// incidentArchivedProbeItem is one archived observation pinned around an
// incident. The JSON field names match the probes.csv columns: time is RFC
// 3339 UTC and state is the stored state token.
type incidentArchivedProbeItem struct {
	Time       string `json:"time"`
	State      string `json:"state"`
	Stage      string `json:"stage"`
	ErrorClass string `json:"error_class"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int    `json:"latency_ms"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail"`
}

// handleIncidentProbes returns the oldest-first archived probes the incident
// page renders and probes.csv exports, from the same IncidentProbes read and
// 40-row cap. An incident with no archived probes is an empty list rather than
// an error; an unknown incident is 404, and a missing or failed incident or
// archive reader is 503.
func (s *server) handleIncidentProbes(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/probes")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	inc, _, _, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident archived probes load failed",
			"event", "incident_archived_probes_load_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	if s.deps.IncidentProbes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"The probe archive is not configured on this instance.")
		return
	}
	rows, err := s.deps.IncidentProbes.IncidentProbes(r.Context(), inc.ID, incidentProbesLimit)
	if err != nil {
		s.deps.Logger.Warn("incident archived probes failed",
			"event", "incident_archived_probes_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Archived probes are temporarily unavailable.")
		return
	}
	if len(rows) > incidentProbesLimit {
		rows = rows[:incidentProbesLimit]
	}

	out := make([]incidentArchivedProbeItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, archivedProbeItem(row))
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}

func archivedProbeItem(row store.ProbeRow) incidentArchivedProbeItem {
	return incidentArchivedProbeItem{
		Time:       row.TS.UTC().Format(time.RFC3339),
		State:      string(row.State),
		Stage:      row.Stage,
		ErrorClass: row.ErrorClass,
		HTTPStatus: row.HTTPStatus,
		LatencyMS:  row.LatencyMS,
		Confidence: row.Confidence,
		Detail:     row.Detail,
	}
}
