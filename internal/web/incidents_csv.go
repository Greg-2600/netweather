package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// incidentsCSVLimit is the same bounded newest-first page the incidents list
// reads. The file is the labelled backtest corpus, not a database dump.
const incidentsCSVLimit = 100

// incidentCSVHeader is the CSV column contract for the incident log. opened_at
// is always set; closed_at is empty while the incident is open. scope is the
// same "scope" or "scope=value" text the incident page shows. annotation is the
// operator's ground truth and deliberately stays out of the Atom feed.
var incidentCSVHeader = []string{
	"id", "opened_at", "closed_at", "verdict", "scope", "headline", "annotation",
}

// handleIncidentsCSV exports the bounded incident log the incidents page draws.
// It reads through the same Incidents call, with the same newest-first order and
// session gate as that page, so the file cannot become a second incident view.
func (s *server) handleIncidentsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Incidents == nil {
		http.Error(w, errIncidentLogNotConfigured.Error(), http.StatusServiceUnavailable)
		return
	}

	rows, err := s.deps.Incidents.Incidents(r.Context(), false, incidentsCSVLimit)
	if err != nil {
		s.deps.Logger.Warn("incident log csv failed",
			"event", "incident_log_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident log unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(rows) > incidentsCSVLimit {
		rows = rows[:incidentsCSVLimit]
	}

	var buf bytes.Buffer
	if err := writeIncidentLogCSV(&buf, rows); err != nil {
		s.deps.Logger.Error("incident log csv failed",
			"event", "incident_log_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident log unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="incidents.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIncidentLogCSV encodes the log with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// Records are separated by CRLF. An empty log is the header alone.
func writeIncidentLogCSV(w io.Writer, rows []store.Incident) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), incidentCSVHeader...)); err != nil {
		return err
	}
	for _, inc := range rows {
		if err := cw.Write(incidentCSVRecord(inc)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func incidentCSVRecord(inc store.Incident) []string {
	closed := ""
	if !inc.ClosedAt.IsZero() {
		closed = inc.ClosedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		inc.ID,
		inc.OpenedAt.UTC().Format(time.RFC3339),
		closed,
		inc.Verdict,
		incidentScopeText(inc),
		inc.Headline,
		inc.Annotation,
	}
}
