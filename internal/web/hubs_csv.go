package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
)

// hubsCSVHeader is the CSV column contract for one us/hub endpoint. The city
// and state are parsed from the name convention, state_label is the same label
// the hub tile shows, and site is the endpoint identity inside the city.
var hubsCSVHeader = []string{
	"city", "state", "site", "id", "host", "state_label", "stage", "error_class",
}

// hubEndpointRow is one placed us/hub endpoint in the hub view's display
// order. Malformed names never reach this row: they stay unplaced.
type hubEndpointRow struct {
	City       string
	State      string
	Site       string
	ID         string
	Host       string
	StateLabel string
	Stage      string
	ErrorClass string
}

// handleHubsCSV exports the same placed endpoints the hub view renders, in
// city-worst then endpoint-severity order. It reads through buildHubsData so
// the page and the file cannot disagree about placement or ordering.
func (s *server) handleHubsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, "hubs are not configured", http.StatusServiceUnavailable)
		return
	}

	view, err := s.buildHubsData(r.Context())
	if err != nil {
		s.deps.Logger.Warn("hubs csv failed",
			"event", "hubs_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "hubs unavailable", http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeHubsCSV(&buf, view.endpoints); err != nil {
		s.deps.Logger.Error("hubs csv failed",
			"event", "hubs_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "hubs unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hubs.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeHubsCSV encodes the placed endpoints with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// Records are separated by CRLF. A fleet with no placed hub endpoint is the
// header alone.
func writeHubsCSV(w io.Writer, rows []hubEndpointRow) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), hubsCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(hubCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func hubCSVRecord(row hubEndpointRow) []string {
	return []string{
		row.City,
		row.State,
		row.Site,
		row.ID,
		row.Host,
		row.StateLabel,
		row.Stage,
		row.ErrorClass,
	}
}
