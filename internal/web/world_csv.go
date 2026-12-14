package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"

	"github.com/Greg-2600/netweather/internal/board"
)

// worldCSVHeader is the CSV column contract for the country tiles the world
// view renders. The per-state count columns use the same wire names as the
// board state vocabulary; feed and level fields are empty when no overlay
// evidence applies to that country.
var worldCSVHeader = []string{
	"code", "targets", "worst",
	"down", "degraded", "blocked", "unknown", "config_error", "unmeasurable",
	"up_reachability", "up",
	"feed", "feed_severity", "level", "level_source", "level_raw",
}

// worldCSVStates fixes the per-state count column order to the world view's
// severity vocabulary, so the file cannot drift from the board's states.
var worldCSVStates = []struct {
	key   string
	state board.State
}{
	{"down", board.StateDown},
	{"degraded", board.StateDegraded},
	{"blocked", board.StateBlocked},
	{"unknown", board.StateUnknown},
	{"config_error", board.StateConfigError},
	{"unmeasurable", board.StateUnmeasurable},
	{"up_reachability", board.StateUpReachability},
	{"up", board.StateUp},
}

// handleWorldCSV exports the same country rows the world view renders, in the
// same worst-first order and with the same feed overlay and bounded level
// evidence. It reads through buildWorldData so the page and the file cannot
// disagree about the rows.
func (s *server) handleWorldCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, "world is not configured", http.StatusServiceUnavailable)
		return
	}

	view, err := s.buildWorldData(r.Context())
	if err != nil {
		s.deps.Logger.Warn("world csv failed",
			"event", "world_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "world unavailable", http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeWorldCSV(&buf, view.Countries); err != nil {
		s.deps.Logger.Error("world csv failed",
			"event", "world_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "world unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="world.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeWorldCSV encodes the country rows with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote,
// or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF. A fleet with no learned countries is
// the header alone.
func writeWorldCSV(w io.Writer, countries []countryView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), worldCSVHeader...)); err != nil {
		return err
	}
	for _, row := range countries {
		if err := cw.Write(worldCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func worldCSVRecord(row countryView) []string {
	counts := make(map[board.State]int, len(row.Counts))
	for _, c := range row.Counts {
		counts[board.State(c.State)] = c.Count
	}
	record := []string{
		row.Code,
		strconv.Itoa(row.Count),
		row.Worst,
	}
	for _, entry := range worldCSVStates {
		record = append(record, strconv.Itoa(counts[entry.state]))
	}
	return append(record,
		row.Feed,
		row.FeedSeverity,
		row.FeedLevel,
		row.FeedLevelSrc,
		row.FeedLevelRaw,
	)
}
