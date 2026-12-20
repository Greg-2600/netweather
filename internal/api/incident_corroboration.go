package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// incidentCorroborationLimit is the same 20-event cap the incident page and its
// corroboration.csv export use. The endpoint and the page share the bound so
// one cannot broaden while the other stays capped.
const incidentCorroborationLimit = 20

// incidentCorroborationItem is one external feed event that overlaps an
// incident. The JSON field names match the corroboration.csv columns: severity
// is the stored numeric value, started_at is RFC 3339 UTC, and ended_at is
// present only when the event has ended.
type incidentCorroborationItem struct {
	Feed      string  `json:"feed"`
	Evidence  string  `json:"evidence"`
	Kind      string  `json:"kind"`
	Place     string  `json:"place"`
	Severity  float64 `json:"severity"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at,omitempty"`
}

// handleIncidentCorroboration returns the up-to-20 overlapping feed events the
// incident page renders and corroboration.csv exports, from the same
// Corroboration read and 20-event cap in reader order. An incident with no
// overlapping event is an empty list rather than an error; an unknown incident
// is 404, and a missing or failed incident or corroboration reader is 503.
func (s *server) handleIncidentCorroboration(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/corroboration")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	inc, _, _, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident corroboration load failed",
			"event", "incident_corroboration_load_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	if s.deps.Corroboration == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Feed corroboration is not configured on this instance.")
		return
	}
	events, err := s.deps.Corroboration.Corroboration(
		r.Context(), inc, time.Now().UTC(), incidentCorroborationLimit)
	if err != nil {
		s.deps.Logger.Warn("incident corroboration failed",
			"event", "incident_corroboration_failed", "component", "http",
			"incident_id", inc.ID, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Feed corroboration is temporarily unavailable.")
		return
	}
	if len(events) > incidentCorroborationLimit {
		events = events[:incidentCorroborationLimit]
	}

	out := make([]incidentCorroborationItem, 0, len(events))
	for _, e := range events {
		item := incidentCorroborationItem{
			Feed:      e.Feed,
			Evidence:  corroborationEvidenceLabel(e.Feed),
			Kind:      e.Kind,
			Place:     corroborationPlace(e.Country, e.ASN),
			Severity:  e.Severity,
			StartedAt: e.StartedAt.UTC().Format(time.RFC3339),
		}
		if !e.EndedAt.IsZero() {
			item.EndedAt = e.EndedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
