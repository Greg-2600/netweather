package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Greg-2600/netweather/internal/ihi"
)

// ihiCSVHeader is the CSV column contract for the health index components.
// index_score repeats on every row because a plain table has no place for a
// separate summary value; a scored row carries score, weight, and evidence,
// while a dropped row carries only the reason.
var ihiCSVHeader = []string{
	"index_score", "component", "outcome", "score", "weight", "evidence_at", "reason",
}

// handleIHICSV exports the same component breakdown the /ihi page renders from
// one Build call: scored components first in the page's order, then the dropped
// components in the page's order. It shares the IHI page's session gate.
func (s *server) handleIHICSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Health == nil {
		http.Error(w, "the health index is not configured", http.StatusServiceUnavailable)
		return
	}

	index := s.deps.Health.Build(r.Context())

	var buf bytes.Buffer
	if err := writeIHICSV(&buf, index); err != nil {
		s.deps.Logger.Error("ihi csv failed",
			"event", "ihi_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "health index unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="ihi.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeIHICSV encodes the index with encoding/csv. UseCRLF and the writer's
// quote rules are RFC 4180: a field that contains a comma, a quote, or a line
// break is enclosed in double quotes, and an embedded quote is doubled. Records
// are separated by CRLF. An index with no components is the header alone.
func writeIHICSV(w io.Writer, index ihi.Index) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), ihiCSVHeader...)); err != nil {
		return err
	}
	score := strconv.FormatFloat(index.Score, 'f', -1, 64)
	for _, part := range index.Parts {
		if err := cw.Write([]string{
			score,
			part.Name,
			"scored",
			strconv.FormatFloat(part.Score, 'f', -1, 64),
			strconv.FormatFloat(part.Weight, 'f', -1, 64),
			part.At.UTC().Format(time.RFC3339),
			"",
		}); err != nil {
			return err
		}
	}
	for _, dropped := range index.Dropped {
		if err := cw.Write([]string{
			score,
			dropped.Name,
			"dropped",
			"",
			"",
			"",
			dropped.Reason,
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
