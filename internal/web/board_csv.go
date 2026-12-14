package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
)

// boardCSVHeader is the CSV column contract for one board snapshot. The columns
// are the target's identity, configured class and sector, learned country, the
// state label the tile shows, the stage of the newest observation, its error
// class, and the newest probe sentence.
var boardCSVHeader = []string{
	"id", "name", "host", "class", "country", "sector", "state", "stage", "error_class", "detail",
}

// handleBoardCSV exports the rows the board renders, in source order. The
// focus, country, and region filters are the same selection the page applies.
// group and density are layout only, so they do not change the file: the
// snapshot is the whole filtered fleet, not one rendered page of it.
func (s *server) handleBoardCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, "board is not configured", http.StatusServiceUnavailable)
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Warn("board csv failed",
			"event", "board_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}
	targets = filterBoardTargets(targets, boardParamsFrom(r))

	var buf bytes.Buffer
	if err := writeBoardCSV(&buf, targets); err != nil {
		s.deps.Logger.Error("board csv failed",
			"event", "board_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="board.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeBoardCSV encodes the snapshot with encoding/csv. UseCRLF and the writer's
// quote rules are RFC 4180: a field that contains a comma, a quote, or a line
// break is enclosed in double quotes, and an embedded quote is doubled. Records
// are separated by CRLF. An empty filtered fleet is the header alone.
func writeBoardCSV(w io.Writer, targets []board.Target) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), boardCSVHeader...)); err != nil {
		return err
	}
	for _, t := range targets {
		if err := cw.Write(boardCSVRecord(t)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// boardCSVRecord is one source-ordered row. country is the learned ISO code,
// not the US-state text a hub tile shows as presentation; state is the same
// label the tile carries, so a bot challenge reads "Bot challenge" while the
// stored state stays blocked (see displayState).
func boardCSVRecord(t board.Target) []string {
	return []string{
		t.ID,
		t.Name,
		t.Host,
		t.Class,
		strings.ToUpper(strings.TrimSpace(t.Country)),
		t.Sector,
		displayState(t),
		t.Stage,
		t.ErrorClass,
		t.Detail,
	}
}
