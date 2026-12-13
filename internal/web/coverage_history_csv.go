package web

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Greg-2600/netweather/internal/store"
)

const (
	coverageHistoryNotConfiguredNote = "Coverage history is not configured on this instance."
	coverageHistoryUnavailableNote   = "Coverage history could not be read. The server log has the details for this request."
)

// coverageHistoryHeader is the CSV column contract for the daily coverage
// trend. It mirrors GET /api/v1/coverage/history: one point per UTC day, with
// the counts the API exposes and the ratio the page draws.
var coverageHistoryHeader = []string{
	"date", "scope", "value", "total", "measurable", "blocked", "unmeasurable", "coverage",
}

var (
	errCoverageHistoryScope = errors.New("scope must be global, sector, country, or asn")
	errCoverageHistoryValue = errors.New("value is required for this scope")
	errCoverageHistoryASN   = errors.New("value must be a positive ASN")
	errCoverageHistoryDays  = errors.New("days must be 1-365")
)

// parseCoverageHistoryQuery applies the same validation as the coverage
// history API. The page's own trend is global, but an operator can download a
// sector, country, or ASN so the panel and the file never disagree about what
// a valid query is.
func parseCoverageHistoryQuery(r *http.Request) (scope, value string, days int, err error) {
	q := r.URL.Query()

	scope = strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "global"
	}
	switch scope {
	case "global", "sector", "country", "asn":
	default:
		return "", "", 0, errCoverageHistoryScope
	}

	value = strings.TrimSpace(q.Get("value"))
	if scope != "global" && value == "" {
		return "", "", 0, errCoverageHistoryValue
	}
	if scope == "asn" {
		n, convErr := strconv.Atoi(value)
		if convErr != nil || n <= 0 {
			return "", "", 0, errCoverageHistoryASN
		}
	}

	rawDays := q.Get("days")
	if rawDays == "" {
		return scope, value, 30, nil
	}
	days, convErr := strconv.Atoi(rawDays)
	if convErr != nil || days < 1 || days > 365 {
		return "", "", 0, errCoverageHistoryDays
	}
	return scope, value, days, nil
}

// handleCoverageHistoryCSV writes the daily snapshots behind the coverage
// trend as RFC 4180 CSV. It is one bounded history read, the same one the JSON
// API and the panel use; a bad query fails here with the API's validation
// rather than returning a partial file.
func (s *server) handleCoverageHistoryCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.CoverageTrend == nil {
		http.Error(w, coverageHistoryNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	scope, value, days, err := parseCoverageHistoryQuery(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	points, err := s.deps.CoverageTrend.CoverageHistory(r.Context(), scope, value, days)
	if err != nil {
		s.deps.Logger.Warn("coverage history csv failed",
			"event", "coverage_history_csv_failed", "component", "http",
			"scope", scope, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, coverageHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeCoverageHistoryCSV(&buf, points); err != nil {
		s.deps.Logger.Error("coverage history csv failed",
			"event", "coverage_history_csv_failed", "component", "http",
			"scope", scope, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, coverageHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+coverageHistoryFilename(scope, value)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeCoverageHistoryCSV encodes the points with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. A valid scope with no snapshots
// is the header alone, never an error.
func writeCoverageHistoryCSV(w io.Writer, points []store.CoveragePoint) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), coverageHistoryHeader...)); err != nil {
		return err
	}
	for _, point := range points {
		if err := cw.Write(coverageHistoryRecord(point)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func coverageHistoryRecord(point store.CoveragePoint) []string {
	coverage := 0.0
	if point.Total > 0 {
		coverage = float64(point.Measurable) / float64(point.Total)
	}
	return []string{
		point.Bucket.UTC().Format("2006-01-02"),
		point.Scope,
		point.ScopeValue,
		strconv.Itoa(point.Total),
		strconv.Itoa(point.Measurable),
		strconv.Itoa(point.Blocked),
		strconv.Itoa(point.Unmeasurable),
		strconv.FormatFloat(coverage, 'f', -1, 64),
	}
}

// coverageHistoryFilename keeps the download name a single quoted parameter
// while naming the scope and, when present, the value it selected. The
// sanitisation is the same replacement the other history exports use.
func coverageHistoryFilename(scope, value string) string {
	name := "coverage-" + scope
	if value != "" {
		name += "-" + value
	}
	return historyCSVFilename(name)
}
