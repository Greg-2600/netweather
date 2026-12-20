package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/incidents"
)

// incidentTargetItem is one affected target on an incident. The JSON field
// names match the targets.csv columns: label is the page's "Name (host)" point
// lookup label or the raw id fallback, and last_up is the RFC 3339 UTC instant
// behind the page's last-seen-up timer, omitted when no timer is shown.
type incidentTargetItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	LastUp string `json:"last_up,omitempty"`
}

// handleIncidentTargets returns the affected targets the incident page lists
// and targets.csv exports, in reader order, using the same point lookups and
// shared label/timer builder. An incident with no affected target is an empty
// list rather than an error; an unknown incident is 404, and a missing or
// failed incident reader is 503.
func (s *server) handleIncidentTargets(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/targets")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	_, _, targetIDs, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident targets load failed",
			"event", "incident_targets_load_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	resolved := incidents.AffectedTargets(r.Context(), s.deps.Source, targetIDs)
	out := make([]incidentTargetItem, 0, len(resolved))
	for _, row := range resolved {
		item := incidentTargetItem{ID: row.ID, Label: row.Label}
		if !row.LastUp.IsZero() {
			item.LastUp = row.LastUp.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
