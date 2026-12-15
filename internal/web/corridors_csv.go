package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
)

// corridorsCSVHeader is the CSV column contract for one corridor summary row.
// The values mirror the corridor table on /corridors: the readable name and
// path, the effective vantage, the newest sample's display values, the
// baseline, and the open step change when one exists.
var corridorsCSVHeader = []string{
	"id", "name", "vantage", "path", "rtt", "baseline", "loss",
	"sampled_at", "state", "kind", "since", "detail",
}

const (
	corridorsCSVNotConfigured = "corridors are not configured"
	corridorsCSVUnavailable   = "corridors unavailable"
)

// handleCorridorsCSV exports the same rows the corridor page renders, in the
// page's order. It reads through buildCorridorsData so the page and the file
// cannot disagree about labels, vantage, baseline, state, or ordering.
func (s *server) handleCorridorsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Corridors == nil {
		http.Error(w, corridorsCSVNotConfigured, http.StatusServiceUnavailable)
		return
	}

	view, err := s.buildCorridorsData(r.Context())
	if err != nil || view.readErr != nil {
		if err == nil {
			err = view.readErr
		}
		s.deps.Logger.Warn("corridors csv failed",
			"event", "corridors_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, corridorsCSVUnavailable, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeCorridorsCSV(&buf, view.Rows); err != nil {
		s.deps.Logger.Error("corridors csv failed",
			"event", "corridors_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, corridorsCSVUnavailable, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="corridors.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeCorridorsCSV encodes the rows with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// Records are separated by CRLF. No configured corridor is the header alone.
func writeCorridorsCSV(w io.Writer, rows []corridorRow) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), corridorsCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(corridorsCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func corridorsCSVRecord(row corridorRow) []string {
	return []string{
		row.ID,
		row.Name,
		row.Vantage,
		row.Path,
		row.RTT,
		row.Baseline,
		row.Loss,
		row.SampledAt,
		row.State,
		row.Kind,
		row.Since,
		row.Detail,
	}
}
