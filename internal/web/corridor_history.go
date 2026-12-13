package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// corridorHistoryCSVSuffix is the export under the corridor page route. Only
// /corridors/{id}/history.csv is the export; the page itself stays at
// /corridors.
const corridorHistoryCSVSuffix = "/history.csv"

const (
	corridorHistoryNotConfiguredNote = "Corridor history is not configured on this instance."
	corridorHistoryUnavailableNote   = "Corridor history could not be read. The server log has the details for this request."
)

// corridorHistoryHeader is the CSV column contract for one corridor's 24-hour
// sample series. The names are the stored fields: the observation time, the
// effective vantage, the like-with-like series key, the path RTT, the far-side
// loss percentage, and whether the sample produced a path estimate.
var corridorHistoryHeader = []string{
	"timestamp", "vantage", "series", "rtt_ms", "loss", "ok",
}

// parseCorridorHistoryPath accepts only /corridors/{id}/history.csv. A blank
// id, an extra path segment, or a different suffix is not a corridor export.
func parseCorridorHistoryPath(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/corridors/")
	if !ok {
		return "", false
	}
	id, ok := strings.CutSuffix(rest, corridorHistoryCSVSuffix)
	if !ok || id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

// handleCorridorHistory writes the 24-hour samples behind one corridor's
// sparkline. It is the same bounded read and the same current-series filter the
// page uses, so the file can never join an old endpoint or vantage to the
// current path. The response is at most a header and the samples in that
// window, so it is buffered and then written once.
func (s *server) handleCorridorHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := parseCorridorHistoryPath(r.URL.Path)
	if !ok {
		http.Error(w, "no such corridor", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Corridors == nil {
		http.Error(w, corridorHistoryNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	var seriesMap map[string]string
	if s.deps.CorridorPlans != nil {
		seriesMap = corridorSeriesMap(s.deps.CorridorPlans.CorridorPlans(r.Context()))
	}

	var statuses []store.CorridorStatus
	var err error
	if seriesMap != nil {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context(), seriesMap)
	} else {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context())
	}
	if err != nil {
		s.deps.Logger.Warn("corridor history csv failed",
			"event", "corridor_history_csv_failed", "component", "http",
			"corridor_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, corridorHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	found := false
	for _, status := range statuses {
		if status.Corridor.ID == id {
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "no such corridor", http.StatusNotFound)
		return
	}

	now := s.now().UTC()
	var samples map[string][]store.CorridorSample
	if seriesMap != nil {
		samples, err = s.deps.Corridors.CorridorSeries(r.Context(), now.Add(-24*time.Hour), seriesMap)
	} else {
		samples, err = s.deps.Corridors.CorridorSeries(r.Context(), now.Add(-24*time.Hour))
	}
	if err != nil {
		s.deps.Logger.Warn("corridor history csv failed",
			"event", "corridor_history_csv_failed", "component", "http",
			"corridor_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, corridorHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeCorridorHistoryCSV(&buf, samples[id]); err != nil {
		s.deps.Logger.Error("corridor history csv failed",
			"event", "corridor_history_csv_failed", "component", "http",
			"corridor_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, corridorHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+historyCSVFilename(id)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeCorridorHistoryCSV encodes the samples with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF. A known corridor with no samples in
// the window is the header alone, never an error.
func writeCorridorHistoryCSV(w io.Writer, samples []store.CorridorSample) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), corridorHistoryHeader...)); err != nil {
		return err
	}
	for _, sample := range samples {
		if err := cw.Write(corridorHistoryRecord(sample)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func corridorHistoryRecord(sample store.CorridorSample) []string {
	return []string{
		sample.TS.UTC().Format(time.RFC3339),
		sample.Vantage,
		sample.Series,
		strconv.FormatFloat(sample.RTTMS, 'f', -1, 64),
		strconv.FormatFloat(sample.Loss, 'f', -1, 64),
		strconv.FormatBool(sample.OK),
	}
}
