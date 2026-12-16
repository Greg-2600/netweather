package web

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// incidentCorroborationCSVSuffix is the feed-corroboration export under the
// incident page route. It is a constant rather than a second mux registration
// so the request keeps the session gate already wrapped around /incidents/.
const incidentCorroborationCSVSuffix = "/corroboration.csv"

// incidentCorroborationLimit is the same 20-event cap the incident page reads.
// The page and the export share the constant so one cannot broaden while the
// other stays bounded.
const incidentCorroborationLimit = 20

// incidentCorroborationNotConfiguredNote and incidentCorroborationUnavailableNote
// are the sentences the incident page and the CSV export use when the
// corroboration reader is missing or failed, so neither surface invents a
// second wording.
const (
	incidentCorroborationNotConfiguredNote = "Feed corroboration is not configured on this instance."
	incidentCorroborationUnavailableNote   = "Feed corroboration is temporarily unavailable."
)

// incidentCorroborationCSVHeader is the CSV column contract for the external
// feed events that overlapped an incident. severity is the stored numeric
// value, and ended_at is empty while an event is ongoing.
var incidentCorroborationCSVHeader = []string{
	"feed", "evidence", "kind", "place", "severity", "started_at", "ended_at",
}

// handleIncidentCorroborationCSV writes the external feed events the incident
// page reads from Corroboration for one incident, in the reader's order and
// capped at the same 20 events. It answers 404 for an unknown incident and 503
// when the log or corroboration reader is missing or the read fails, without
// writing a CSV.
func (s *server) handleIncidentCorroborationCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.Corroboration == nil {
		http.Error(w, incidentCorroborationNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	events, err := s.deps.Corroboration.Corroboration(r.Context(), inc, time.Now().UTC(), incidentCorroborationLimit)
	if err != nil {
		s.deps.Logger.Warn("incident corroboration csv failed",
			"event", "incident_corroboration_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, incidentCorroborationUnavailableNote, http.StatusServiceUnavailable)
		return
	}
	if len(events) > incidentCorroborationLimit {
		events = events[:incidentCorroborationLimit]
	}

	var buf bytes.Buffer
	if err := writeIncidentCorroborationCSV(&buf, events); err != nil {
		s.deps.Logger.Error("incident corroboration csv failed",
			"event", "incident_corroboration_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, incidentCorroborationUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentCorroborationCSVFilename(inc.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIncidentCorroborationCSV encodes the overlapping feed events with
// encoding/csv. UseCRLF and the writer's quote rules are RFC 4180: a field
// that contains a comma, a quote, or a line break is enclosed in double
// quotes, and an embedded quote is doubled. Records are separated by CRLF.
// The reader's order is kept. No overlapping event is the header alone.
func writeIncidentCorroborationCSV(w io.Writer, events []store.ExternalEvent) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), incidentCorroborationCSVHeader...)); err != nil {
		return err
	}
	for _, e := range events {
		if err := cw.Write(incidentCorroborationRecord(e)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func incidentCorroborationRecord(e store.ExternalEvent) []string {
	ended := ""
	if !e.EndedAt.IsZero() {
		ended = e.EndedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		e.Feed,
		feedEvidenceLabel(e.Feed),
		e.Kind,
		corroborationPlace(e.Country, e.ASN),
		strconv.FormatFloat(e.Severity, 'f', -1, 64),
		e.StartedAt.UTC().Format(time.RFC3339),
		ended,
	}
}

// incidentCorroborationCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other incident exports.
func incidentCorroborationCSVFilename(id string) string {
	return incidentCSVFilename(id, "corroboration.csv")
}
