package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/incidents"
)

// incidentTimelineItem is one milestone on an incident's public timeline. It
// mirrors the incident page and timeline CSV: opened, closed, and the time an
// operator annotation was recorded.
type incidentTimelineItem struct {
	Time  string `json:"time"`
	State string `json:"state"`
	Text  string `json:"text"`
}

// handleIncidentTimeline returns the ordered milestones the incident page
// renders from the same stored incident row. Annotation text stays on the
// incident object; the milestone says only that ground truth was recorded.
func (s *server) handleIncidentTimeline(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/timeline")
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
		s.deps.Logger.Error("incident timeline load failed",
			"event", "incident_timeline_load_failed", "component", "http",
			"incident_id", id, "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	milestones := incidents.Timeline(inc)
	out := make([]incidentTimelineItem, 0, len(milestones))
	for _, m := range milestones {
		out = append(out, incidentTimelineItem{
			Time:  m.At.UTC().Format(time.RFC3339),
			State: m.State,
			Text:  m.Text,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
