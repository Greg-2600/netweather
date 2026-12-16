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

// targetCorroborationCSVSuffix is the feed-corroboration export under the
// target page route. It is a constant rather than a second mux registration so
// the request keeps the session gate already wrapped around /targets/.
const targetCorroborationCSVSuffix = "/corroboration.csv"

// targetCorroborationLimit is the same 10-event cap the target page reads. The
// page and the export share the constant so one cannot broaden while the other
// stays bounded.
const targetCorroborationLimit = 10

// targetCorroborationWindow is the 24-hour lookback shared by the target page
// and its corroboration CSV.
const targetCorroborationWindow = 24 * time.Hour

// targetCorroborationNotConfiguredNote and targetCorroborationUnavailableNote
// are the sentences the target page and the CSV export use when the
// corroboration reader is missing or failed, so neither surface invents a
// second wording.
const (
	targetCorroborationNotConfiguredNote = "Feed corroboration is not configured on this instance."
	targetCorroborationUnavailableNote   = "Feed corroboration is temporarily unavailable."
	targetCorroborationNoScopeNote       = "No country or ASN is learned yet, so there is no scope to match."
	targetCorroborationEmptyNote         = "No feed event in this target's country or ASN in the last 24 hours."
)

// targetCorroborationCSVHeader is the CSV column contract for external feed
// events matched to a target's country or ASN. severity is the stored numeric
// value, and ended_at is empty while an event is ongoing.
var targetCorroborationCSVHeader = []string{
	"feed", "evidence", "kind", "place", "severity", "started_at", "ended_at",
}

// handleTargetCorroborationCSV writes the external feed events the target page
// reads from ScopeCorroboration, in the reader's order and capped at the same
// 10 events. It answers 404 for an unknown target and 503 when the
// corroboration reader is missing or the read fails, without writing a CSV.
func (s *server) handleTargetCorroborationCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.TargetCorroboration == nil {
		http.Error(w, targetCorroborationNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	var events []store.ExternalEvent
	// With no learned country or ASN the target page shows no events, so the
	// export keeps the header alone instead of querying a scope that is empty.
	if t.Country != "" || t.ASN != 0 {
		events, err = s.deps.TargetCorroboration.ScopeCorroboration(
			r.Context(), t.Country, t.ASN, targetPageNow().Add(-targetCorroborationWindow), targetCorroborationLimit)
		if err != nil {
			s.deps.Logger.Warn("target corroboration csv failed",
				"event", "target_corroboration_csv_failed", "component", "http",
				"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
			http.Error(w, targetCorroborationUnavailableNote, http.StatusServiceUnavailable)
			return
		}
	}
	if len(events) > targetCorroborationLimit {
		events = events[:targetCorroborationLimit]
	}

	var buf bytes.Buffer
	if err := writeTargetCorroborationCSV(&buf, events); err != nil {
		s.deps.Logger.Error("target corroboration csv failed",
			"event", "target_corroboration_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetCorroborationUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetCorroborationCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetCorroborationCSV encodes the matched feed events with
// encoding/csv. UseCRLF and the writer's quote rules are RFC 4180: a field
// that contains a comma, a quote, or a line break is enclosed in double
// quotes, and an embedded quote is doubled. Records are separated by CRLF.
// The reader's order is kept. No matching event is the header alone.
func writeTargetCorroborationCSV(w io.Writer, events []store.ExternalEvent) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetCorroborationCSVHeader...)); err != nil {
		return err
	}
	for _, e := range events {
		if err := cw.Write(targetCorroborationRecord(e)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetCorroborationRecord(e store.ExternalEvent) []string {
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

// targetCorroborationCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetCorroborationCSVFilename(id string) string {
	return targetCSVFilename(id, "corroboration.csv")
}
