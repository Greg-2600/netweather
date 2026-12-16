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

// targetProviderCSVSuffix is the provider-status export under the target page
// route. It is a constant rather than a second mux registration so the request
// keeps the session gate already wrapped around /targets/.
const targetProviderCSVSuffix = "/provider.csv"

// targetProviderLimit is the same 10-event cap the target page reads. The page
// and the export share the constant so one cannot broaden while the other
// stays bounded.
const targetProviderLimit = 10

// targetProviderWindow is the 24-hour lookback shared by the target page and
// its provider-status CSV.
const targetProviderWindow = 24 * time.Hour

// targetProviderNotConfiguredNote and targetProviderUnavailableNote are the
// sentences the target page and the CSV export share when the provider reader
// is missing or failed, so neither surface invents a second wording.
const (
	targetProviderNotConfiguredNote = "Provider status is not configured on this instance."
	targetProviderUnavailableNote   = "Provider status is temporarily unavailable."
)

// targetProviderCSVHeader is the CSV column contract for events from a
// target's declared status page. severity is the stored numeric value, and
// ended_at is empty while an event is ongoing.
var targetProviderCSVHeader = []string{
	"feed", "evidence", "kind", "place", "severity", "started_at", "ended_at",
}

// handleTargetProviderCSV writes the events the target page reads from its
// declared status page through ProviderCorroboration, in the reader's order
// and capped at the same 10 events. A target with no declared page yields the
// header alone without querying the reader. It answers 404 for an unknown
// target and 503 when the provider reader is missing or the read fails,
// without writing a CSV.
func (s *server) handleTargetProviderCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.Provider == nil {
		http.Error(w, targetProviderNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	var events []store.ExternalEvent
	// A target with no declared status page has no provider claim, so the page
	// omits the panel and the export keeps the header alone instead of querying
	// an empty URL.
	if t.StatusURL != "" {
		events, err = s.deps.Provider.ProviderCorroboration(
			r.Context(), t.StatusURL, targetPageNow().Add(-targetProviderWindow), targetProviderLimit)
		if err != nil {
			s.deps.Logger.Warn("target provider csv failed",
				"event", "target_provider_csv_failed", "component", "http",
				"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
			http.Error(w, targetProviderUnavailableNote, http.StatusServiceUnavailable)
			return
		}
	}
	if len(events) > targetProviderLimit {
		events = events[:targetProviderLimit]
	}

	var buf bytes.Buffer
	if err := writeTargetProviderCSV(&buf, events); err != nil {
		s.deps.Logger.Error("target provider csv failed",
			"event", "target_provider_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetProviderUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetProviderCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetProviderCSV encodes the provider-status events with
// encoding/csv. UseCRLF and the writer's quote rules are RFC 4180: a field
// that contains a comma, a quote, or a line break is enclosed in double
// quotes, and an embedded quote is doubled. Records are separated by CRLF.
// The reader's order is kept. No event is the header alone.
func writeTargetProviderCSV(w io.Writer, events []store.ExternalEvent) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetProviderCSVHeader...)); err != nil {
		return err
	}
	for _, e := range events {
		if err := cw.Write(targetProviderRecord(e)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetProviderRecord(e store.ExternalEvent) []string {
	ended := ""
	if !e.EndedAt.IsZero() {
		ended = e.EndedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		e.Feed,
		feedEvidenceLabel(e.Feed),
		e.Kind,
		corroborationPlace(e.Country, e.ASN),
		strconv.FormatFloat(e.Severity, 'f', -1, 64),
		e.StartedAt.UTC().Format(time.RFC3339),
		ended,
	}
}

// targetProviderCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetProviderCSVFilename(id string) string {
	return targetCSVFilename(id, "provider.csv")
}
