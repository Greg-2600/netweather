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

// coverageStaleTargetsCSVHeader is the CSV column contract for the stale
// targets the coverage page renders. Each row is one target the scheduler has
// not reached within three of its own intervals, in the page's order.
var coverageStaleTargetsCSVHeader = []string{
	"id", "host", "state", "last_probe", "age_seconds",
}

// handleCoverageStaleTargetsCSV exports the current stale targets from one
// Coverage read, in the page's order. It shares the coverage page's session
// gate and never triggers a second snapshot read for the trend or the rest of
// the panel.
func (s *server) handleCoverageStaleTargetsCSV(w http.ResponseWriter, r *http.Request) {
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
	now := time.Now().UTC()
	cov, err := s.deps.Coverage.Coverage(r.Context(), vantage, now)
	if err != nil {
		s.deps.Logger.Warn("coverage stale targets csv failed",
			"event", "coverage_stale_targets_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "coverage unavailable", http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeCoverageStaleTargetsCSV(&buf, cov.Stale, now); err != nil {
		s.deps.Logger.Error("coverage stale targets csv failed",
			"event", "coverage_stale_targets_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "coverage unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="coverage-stale-targets.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeCoverageStaleTargetsCSV encodes the stale rows with encoding/csv.
// UseCRLF and the writer's quote rules are RFC 4180: a field that contains a
// comma, a quote, or a line break is enclosed in double quotes, and an embedded
// quote is doubled. Records are separated by CRLF. No stale targets is the
// header alone. A never-probed target leaves last_probe and age_seconds empty.
func writeCoverageStaleTargetsCSV(w io.Writer, stale []store.StaleTarget, now time.Time) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), coverageStaleTargetsCSVHeader...)); err != nil {
		return err
	}
	for _, target := range stale {
		if err := cw.Write(coverageStaleTargetRecord(target, now)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func coverageStaleTargetRecord(target store.StaleTarget, now time.Time) []string {
	lastProbe := ""
	ageSeconds := ""
	if !target.LastProbe.IsZero() {
		lastProbe = target.LastProbe.UTC().Format(time.RFC3339)
		ageSeconds = strconv.FormatInt(int64(now.Sub(target.LastProbe)/time.Second), 10)
	}
	return []string{
		target.ID,
		target.Host,
		target.State,
		lastProbe,
		ageSeconds,
	}
}
