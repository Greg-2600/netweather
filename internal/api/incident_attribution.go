package api

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/Greg-2600/netweather/internal/store"
)

// handleIncidentAttribution returns the stored ranked attribution rows the
// incident page and attribution.csv show for one incident, ordered by rank with
// equal ranks kept in the reader's order. An incident with no attribution is an
// empty list rather than an error.
func (s *server) handleIncidentAttribution(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/attribution")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	_, attrs, _, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident attribution load failed",
			"event", "incident_attribution_load_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	ordered := append([]store.Attribution(nil), attrs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Rank < ordered[j].Rank
	})
	out := make([]attributionItem, 0, len(ordered))
	for _, a := range ordered {
		out = append(out, attributionItem{
			Rank: a.Rank, Kind: a.Kind, Value: a.Value,
			Failing: a.Failing, Total: a.Total, Share: a.Share, Score: a.Score,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
