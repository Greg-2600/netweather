package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// targetStateChangesCSVSuffix is the state-change export under the target page
// route. It is a constant rather than a second mux registration so the request
// keeps the session gate already wrapped around /targets/.
const targetStateChangesCSVSuffix = "/changes.csv"

// targetStateChangesLimit is the same 20-row cap the target page reads. The
// page and the export share the constant so one cannot broaden while the other
// stays bounded.
const targetStateChangesLimit = 20

// stateChangesNotConfiguredNote and stateChangesUnavailableNote are the
// sentences the target page and the CSV export use when state history is
// missing or failed, so neither surface invents a second wording.
const (
	stateChangesNotConfiguredNote = "State history is not configured on this instance."
	stateChangesUnavailableNote   = "State history is temporarily unavailable."
)

// stateChangesCSVHeader is the CSV column contract for one target's confirmed
// transitions. changed_at is RFC 3339 UTC; from and to are the state labels
// the target page's State changes table shows.
var stateChangesCSVHeader = []string{
	"changed_at", "from", "to", "reason",
}

// handleTargetStateChangesCSV writes the newest-first state changes the target
// page reads for the configured vantage, capped at the same 20 rows. It answers
// 404 for an unknown target and 503 when the reader is missing or the read
// fails, without writing a CSV.
func (s *server) handleTargetStateChangesCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.Changes == nil {
		http.Error(w, stateChangesNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	changes, err := s.deps.Changes.StateChanges(r.Context(), t.ID, vantage, targetStateChangesLimit)
	if err != nil {
		s.deps.Logger.Warn("state changes csv failed",
			"event", "state_changes_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, stateChangesUnavailableNote, http.StatusServiceUnavailable)
		return
	}
	if len(changes) > targetStateChangesLimit {
		changes = changes[:targetStateChangesLimit]
	}

	var buf bytes.Buffer
	if err := writeStateChangesCSV(&buf, changes); err != nil {
		s.deps.Logger.Error("state changes csv failed",
			"event", "state_changes_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, stateChangesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+stateChangesCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeStateChangesCSV encodes the transitions with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote is
// doubled. Records are separated by CRLF. No transitions is the header alone.
func writeStateChangesCSV(w io.Writer, changes []store.StateChange) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), stateChangesCSVHeader...)); err != nil {
		return err
	}
	for _, change := range changes {
		if err := cw.Write(stateChangesCSVRecord(change)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func stateChangesCSVRecord(change store.StateChange) []string {
	return []string{
		change.TS.UTC().Format(time.RFC3339),
		change.From.Text(),
		change.To.Text(),
		change.Reason,
	}
}

// stateChangesCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// target history export.
func stateChangesCSVFilename(id string) string {
	return targetCSVFilename(id, "changes.csv")
}
