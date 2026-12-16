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

// targetHourlyCSVSuffix is the 24-hour hourly-history export under the target
// page route. It is a constant rather than a second mux registration so the
// request keeps the session gate already wrapped around /targets/.
const targetHourlyCSVSuffix = "/hourly.csv"

// The target page's Last 24 hours strip and its CSV export share one bounded
// read: 1h rollup buckets over the trailing 24 hours.
const (
	targetStripResolution = "1h"
	targetStripWindow     = 24 * time.Hour
)

// The strip messages are shared by the target page and its CSV export, so a
// download and the page do not describe an empty or failed read differently.
const (
	targetStripNotConfiguredNote = "24-hour history is not configured on this instance."
	targetStripUnavailableNote   = "24-hour history is temporarily unavailable."
	targetStripEmptyNote         = "No hourly rollups yet; the fold runs every ten minutes."
)

// targetHourlyCSVHeader is the CSV column contract for the hourly rollups
// behind the target page's Last 24 hours strip. time is the RFC 3339 UTC
// bucket start; healthy is up + degraded, the count the strip's bar uses;
// the EWMA columns are smoothed milliseconds where zero means no latency
// sample, not a percentile.
var targetHourlyCSVHeader = []string{
	"time", "observations", "up", "degraded", "down", "blocked", "unknown",
	"healthy", "ewma_50_ms", "ewma_95_ms",
}

// handleTargetHourlyCSV writes the oldest-first hourly buckets behind the
// target page's Last 24 hours strip from the same bounded 1h series read. It
// answers 404 for an unknown target and 503 when the reader is missing or the
// read fails, without writing a CSV.
func (s *server) handleTargetHourlyCSV(w http.ResponseWriter, r *http.Request, id string) {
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
		http.Error(w, targetStripNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	now := targetPageNow()
	points, err := s.deps.Series.Series(r.Context(), t.ID, vantage, targetStripResolution,
		now.Add(-targetStripWindow), now)
	if err != nil {
		s.deps.Logger.Warn("target hourly csv failed",
			"event", "target_hourly_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetStripUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeTargetHourlyCSV(&buf, points); err != nil {
		s.deps.Logger.Error("target hourly csv failed",
			"event", "target_hourly_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetStripUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetHourlyCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetHourlyCSV encodes the hourly rollups with encoding/csv. UseCRLF
// and the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF. No hourly rollups is the header
// alone.
func writeTargetHourlyCSV(w io.Writer, points []store.Rollup) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetHourlyCSVHeader...)); err != nil {
		return err
	}
	for _, point := range points {
		if err := cw.Write(targetHourlyCSVRecord(point)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetHourlyCSVRecord(point store.Rollup) []string {
	return []string{
		point.Bucket.UTC().Format(time.RFC3339),
		strconv.Itoa(point.N),
		strconv.Itoa(point.Up),
		strconv.Itoa(point.Degraded),
		strconv.Itoa(point.Down),
		strconv.Itoa(point.Blocked),
		strconv.Itoa(point.Unknown),
		strconv.Itoa(stripHealthy(point)),
		strconv.Itoa(point.Ewma50MS),
		strconv.Itoa(point.Ewma95MS),
	}
}

// targetHourlyCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetHourlyCSVFilename(id string) string {
	return targetCSVFilename(id, "hourly.csv")
}
