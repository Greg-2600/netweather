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

// targetRecentProbesCSVSuffix is the recent-probes export under the target page
// route. It is a constant rather than a second mux registration so the request
// keeps the session gate already wrapped around /targets/.
const targetRecentProbesCSVSuffix = "/probes.csv"

// targetRecentProbesLimit is the same 20-row cap the target page reads. The
// page and the export share the constant so one cannot broaden while the other
// stays bounded.
const targetRecentProbesLimit = 20

// probeHistoryNotConfiguredNote matches the target page's unconfigured probe
// history sentence; probeHistoryUnavailableNote is the export's sentence for a
// failed read.
const (
	probeHistoryNotConfiguredNote = "Probe history is not configured on this instance."
	probeHistoryUnavailableNote   = "Probe history is temporarily unavailable."
)

// probeRowsCSVHeader is the CSV column contract shared by exports of stored
// observations (target recent probes and incident archived probes). time is
// RFC 3339 UTC; state is the stored state token the probes API uses, and the
// remaining fields mirror store.ProbeRow.
var probeRowsCSVHeader = []string{
	"time", "state", "stage", "error_class", "http_status", "latency_ms", "confidence", "detail",
}

// handleTargetRecentProbesCSV writes the newest-first recent probes the target
// page reads for the configured vantage, capped at the same 20 rows. It answers
// 404 for an unknown target and 503 when the reader is missing or the read
// fails, without writing a CSV.
func (s *server) handleTargetRecentProbesCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.History == nil {
		http.Error(w, probeHistoryNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	probes, err := s.deps.History.RecentProbes(r.Context(), t.ID, vantage, targetRecentProbesLimit)
	if err != nil {
		s.deps.Logger.Warn("recent probes csv failed",
			"event", "recent_probes_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, probeHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}
	if len(probes) > targetRecentProbesLimit {
		probes = probes[:targetRecentProbesLimit]
	}

	var buf bytes.Buffer
	if err := writeProbeRowsCSV(&buf, probes); err != nil {
		s.deps.Logger.Error("recent probes csv failed",
			"event", "recent_probes_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, probeHistoryUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+recentProbesCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeProbeRowsCSV encodes stored observations with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// Records are separated by CRLF. No probes is the header alone.
func writeProbeRowsCSV(w io.Writer, probes []store.ProbeRow) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), probeRowsCSVHeader...)); err != nil {
		return err
	}
	for _, probe := range probes {
		if err := cw.Write(probeRowsCSVRecord(probe)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func probeRowsCSVRecord(probe store.ProbeRow) []string {
	return []string{
		probe.TS.UTC().Format(time.RFC3339),
		string(probe.State),
		probe.Stage,
		probe.ErrorClass,
		strconv.Itoa(probe.HTTPStatus),
		strconv.Itoa(probe.LatencyMS),
		probe.Confidence,
		probe.Detail,
	}
}

// recentProbesCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func recentProbesCSVFilename(id string) string {
	return targetCSVFilename(id, "probes.csv")
}
