package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// serveTargetSources returns the provenance rows behind a target's Source
// table from the same TargetSources read and reader order as the target page
// and its sources.csv export. The JSON field names match the CSV columns:
// source, fetched_at (RFC 3339 UTC, omitted when unknown), and the full stored
// sha256. An unknown target is 404, and a missing or failed target or
// provenance reader is 503. A known target with no recorded source is an
// empty list, not an error.
func (s *server) serveTargetSources(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Targets == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Targets are not configured on this instance.")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	row, err := s.deps.Targets.TargetByID(r.Context(), vantage, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Targets are temporarily unavailable.")
		return
	}

	if s.deps.Provenance == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Provenance is not configured on this instance.")
		return
	}
	sources, err := s.deps.Provenance.TargetSources(r.Context(), row.ID)
	if err != nil {
		s.deps.Logger.Warn("target sources failed",
			"event", "target_sources_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Provenance is temporarily unavailable.")
		return
	}

	out := make([]targetSourceItem, 0, len(sources))
	for _, src := range sources {
		item := targetSourceItem{
			Source: src.Source,
			SHA256: src.SHA256,
		}
		if !src.FetchedAt.IsZero() {
			item.FetchedAt = src.FetchedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
