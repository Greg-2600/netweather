package web

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Greg-2600/netweather/internal/store"
)

// incidentAttributionCSVSuffix is the attribution export under the incident
// page route. It is a constant rather than a second mux registration so the
// request keeps the session gate already wrapped around /incidents/.
const incidentAttributionCSVSuffix = "/attribution.csv"

// incidentAttributionCSVHeader is the CSV column contract for the stored
// ranked attribution rows the incident page renders. share and score are the
// stored numeric values, not the page's percentage and rounded labels.
var incidentAttributionCSVHeader = []string{
	"rank", "kind", "value", "failing", "total", "share", "score",
}

// handleIncidentAttributionCSV writes the stored attribution candidates the
// incident page renders for one incident, in rank order. It answers 404 for an
// unknown incident and 503 when the incident reader is missing or the read
// fails, without writing a CSV.
func (s *server) handleIncidentAttributionCSV(w http.ResponseWriter, r *http.Request, id string) {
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

	inc, attrs, _, err := s.deps.Incidents.IncidentByID(r.Context(), id)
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
	if err := writeIncidentAttributionCSV(&buf, attrs); err != nil {
		s.deps.Logger.Error("incident attribution csv failed",
			"event", "incident_attribution_csv_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "incident attribution unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentAttributionCSVFilename(inc.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIncidentAttributionCSV encodes the attribution rows with encoding/csv.
// UseCRLF and the writer's quote rules are RFC 4180: a field that contains a
// comma, a quote, or a line break is enclosed in double quotes, and an embedded
// quote is doubled. Records are separated by CRLF. The rows are ordered by
// rank, stably, so equal ranks keep the reader's order. No attribution is the
// header alone.
func writeIncidentAttributionCSV(w io.Writer, attrs []store.Attribution) error {
	ordered := append([]store.Attribution(nil), attrs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Rank < ordered[j].Rank
	})

	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), incidentAttributionCSVHeader...)); err != nil {
		return err
	}
	for _, a := range ordered {
		if err := cw.Write(incidentAttributionRecord(a)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func incidentAttributionRecord(a store.Attribution) []string {
	return []string{
		strconv.Itoa(a.Rank),
		a.Kind,
		a.Value,
		strconv.Itoa(a.Failing),
		strconv.Itoa(a.Total),
		strconv.FormatFloat(a.Share, 'f', -1, 64),
		strconv.FormatFloat(a.Score, 'f', -1, 64),
	}
}

// incidentAttributionCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other incident exports.
func incidentAttributionCSVFilename(id string) string {
	return incidentCSVFilename(id, "attribution.csv")
}
