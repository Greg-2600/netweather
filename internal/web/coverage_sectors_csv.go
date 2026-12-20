package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// coverageSectorsCSVHeader is the CSV column contract for the sector table the
// coverage page renders. Each row is one sector bucket from the same Coverage
// read as the page, in the page's order.
var coverageSectorsCSVHeader = []string{
	"sector", "total", "measurable", "unmeasurable", "coverage",
}

// handleCoverageSectorsCSV exports the current sector rows from one Coverage
// read, in the page's order. It shares the coverage page's session gate and
// never triggers a second snapshot read for the trend or the rest of the
// panel.
func (s *server) handleCoverageSectorsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Coverage == nil {
		http.Error(w, errCoverageNotConfigured.Error(), http.StatusServiceUnavailable)
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	cov, err := s.deps.Coverage.Coverage(r.Context(), vantage, time.Now().UTC())
	if err != nil {
		s.deps.Logger.Warn("coverage sectors csv failed",
			"event", "coverage_sectors_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "coverage unavailable", http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeCoverageSectorsCSV(&buf, cov.Sectors); err != nil {
		s.deps.Logger.Error("coverage sectors csv failed",
			"event", "coverage_sectors_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "coverage unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="coverage-sectors.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeCoverageSectorsCSV encodes the buckets with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a quote,
// or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF. No sector has a target is the header
// alone.
func writeCoverageSectorsCSV(w io.Writer, buckets []store.CoverageBucket) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), coverageSectorsCSVHeader...)); err != nil {
		return err
	}
	for _, bucket := range buckets {
		if err := cw.Write(coverageSectorRecord(bucket)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func coverageSectorRecord(bucket store.CoverageBucket) []string {
	coverage := 0.0
	if bucket.Total > 0 {
		coverage = float64(bucket.Measurable) / float64(bucket.Total)
	}
	return []string{
		bucket.Value,
		strconv.Itoa(bucket.Total),
		strconv.Itoa(bucket.Measurable),
		strconv.Itoa(bucket.Unmeasurable),
		strconv.FormatFloat(coverage, 'f', -1, 64),
	}
}
