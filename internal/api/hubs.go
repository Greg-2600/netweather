package api

import (
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// hubEndpointItem is one placed us/hub endpoint. The JSON field names match
// the hub view and hubs.csv columns.
type hubEndpointItem struct {
	City       string `json:"city"`
	State      string `json:"state"`
	Site       string `json:"site"`
	ID         string `json:"id"`
	Host       string `json:"host"`
	StateLabel string `json:"state_label"`
	Stage      string `json:"stage"`
	ErrorClass string `json:"error_class"`
}

// handleHubs returns the placed us/hub endpoints behind the hub view and
// hubs.csv, in city-worst then endpoint-severity order, from the same shared
// builder. Malformed names and non-us/hub targets are omitted rather than
// guessed into a city/state. No placed endpoint is an empty list, a missing
// source or failed snapshot is 503, and the internal error stays in the log.
func (s *server) handleHubs(w http.ResponseWriter, r *http.Request) {
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"hubs are not configured")
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("hubs snapshot failed",
			"event", "hubs_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"hubs unavailable")
		return
	}

	rows := board.BuildHubs(targets, time.Now().UTC()).Rows()
	out := make([]hubEndpointItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, hubEndpointItem{
			City:       row.City,
			State:      row.State,
			Site:       row.Site,
			ID:         row.ID,
			Host:       row.Host,
			StateLabel: row.StateLabel,
			Stage:      row.Stage,
			ErrorClass: row.ErrorClass,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
