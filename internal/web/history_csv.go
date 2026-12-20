package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// targetHistoryCSVSuffix is the export under the target page route. It is a
// constant rather than a second mux registration so the request keeps the
// session gate already wrapped around /targets/.
const targetHistoryCSVSuffix = "/history.csv"

// uptimeHistoryHeader is the CSV column contract for one target's daily strip.
// The names match the cells: the date, the judged observations, the three
// judged counts, and the state the cell paints. A day with nothing judged is
// the words "no data", never a blank that could be read as up.
var uptimeHistoryHeader = []string{
	"date", "judged observations", "up", "degraded", "down", "state",
}

// handleTargetHistoryCSV writes the 30 UTC days behind the target page strip.
// The read is that strip's daily series call: one bounded window, not the raw
// probe table and not a per-day query. The response is at most a header and
// those days, so it is buffered and then written once.
func (s *server) handleTargetHistoryCSV(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}

	t, found, err := s.lookupTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "The target could not be read. The server log has the details for this request.",
			http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}
	if s.deps.Series == nil {
		http.Error(w, uptimeNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	now := targetPageNow()
	points, err := s.deps.Series.Series(r.Context(), t.ID, vantage, "1d", now.Add(-dailyUptimeWindow()), now)
	if err != nil {
		s.deps.Logger.Warn("uptime history csv failed",
			"event", "uptime_history_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, uptimeUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeUptimeHistoryCSV(&buf, uptimeDays(now, points)); err != nil {
		s.deps.Logger.Error("uptime history csv failed",
			"event", "uptime_history_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, uptimeUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+historyCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeUptimeHistoryCSV encodes the strip with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote,
// or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF.
func writeUptimeHistoryCSV(w io.Writer, days []uptimeDayView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), uptimeHistoryHeader...)); err != nil {
		return err
	}
	for _, day := range days {
		if err := cw.Write(uptimeHistoryRecord(day)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func uptimeHistoryRecord(day uptimeDayView) []string {
	return []string{
		day.Date,
		strconv.Itoa(day.Judged),
		strconv.Itoa(day.Up),
		strconv.Itoa(day.Degraded),
		strconv.Itoa(day.Down),
		uptimeHistoryState(day.State),
	}
}

// uptimeHistoryState is the cell state in the file. The strip's internal
// nodata token is the words "no data", so a spreadsheet does not treat an
// empty state as a healthy day.
func uptimeHistoryState(state string) string {
	if state == uptimeDayNoData {
		return "no data"
	}
	return state
}

// historyCSVFilename keeps the download name inside a quoted Content-Disposition
// parameter. It uses the same conservative character set as the other target
// exports, so the filename reflects the target's own id suffix.
func historyCSVFilename(id string) string {
	return targetCSVFilename(id, "history.csv")
}

// targetCSVFilename keeps one download name inside a quoted Content-Disposition
// parameter. Anything outside a conservative set becomes an underscore, so a
// target id cannot break the header with a quote or a newline.
func targetCSVFilename(id, suffix string) string {
	return safeCSVFilename(id, "target", suffix)
}

// incidentCSVFilename keeps an incident download name inside a quoted
// Content-Disposition parameter with the same character replacement used by
// the target exports.
func incidentCSVFilename(id, suffix string) string {
	return safeCSVFilename(id, "incident", suffix)
}

func safeCSVFilename(id, fallback, suffix string) string {
	var b strings.Builder
	for _, r := range id {
		if b.Len() >= 80 {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), ".")
	if name == "" {
		name = fallback
	}
	return name + "-" + suffix
}
