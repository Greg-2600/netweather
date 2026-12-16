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

// targetSourcesCSVSuffix is the provenance export under the target page route.
// It is a constant rather than a second mux registration so the request keeps
// the session gate already wrapped around /targets/.
const targetSourcesCSVSuffix = "/sources.csv"

// targetSourcesNotConfiguredNote and targetSourcesUnavailableNote are the
// sentences for an unwired or failed provenance reader, so the CSV export and
// the target page share the failure wording.
const (
	targetSourcesNotConfiguredNote = "Provenance is not configured on this instance."
	targetSourcesUnavailableNote   = "Provenance is temporarily unavailable."
)

// targetSourcesCSVHeader is the CSV column contract for target provenance.
// fetched_at is RFC 3339 UTC and empty when unknown; sha256 is the full stored
// payload hash, not the page's 12-character abbreviation.
var targetSourcesCSVHeader = []string{
	"source", "fetched_at", "sha256",
}

// handleTargetSourcesCSV writes the provenance rows the target page reads from
// TargetSources, in the reader's order. It answers 404 for an unknown target
// and 503 when the provenance reader is missing or the read fails, without
// writing a CSV.
func (s *server) handleTargetSourcesCSV(w http.ResponseWriter, r *http.Request, id string) {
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
	if s.deps.Provenance == nil {
		http.Error(w, targetSourcesNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	sources, err := s.deps.Provenance.TargetSources(r.Context(), t.ID)
	if err != nil {
		s.deps.Logger.Warn("target provenance csv failed",
			"event", "target_provenance_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetSourcesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeTargetSourcesCSV(&buf, sources); err != nil {
		s.deps.Logger.Error("target provenance csv failed",
			"event", "target_provenance_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetSourcesUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetSourcesCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeTargetSourcesCSV encodes provenance rows with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. The reader's order is kept. No
// recorded source is the header alone.
func writeTargetSourcesCSV(w io.Writer, sources []store.TargetSource) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), targetSourcesCSVHeader...)); err != nil {
		return err
	}
	for _, src := range sources {
		if err := cw.Write(targetSourcesCSVRecord(src)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func targetSourcesCSVRecord(src store.TargetSource) []string {
	fetched := ""
	if !src.FetchedAt.IsZero() {
		fetched = src.FetchedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		src.Source,
		fetched,
		src.SHA256,
	}
}

// targetSourcesCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetSourcesCSVFilename(id string) string {
	return targetCSVFilename(id, "sources.csv")
}
