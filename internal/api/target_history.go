package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/uptime"
)

// targetHistoryItem is one UTC day in the same 30-day window as the target
// page strip and its CSV export. Judged is up + degraded + down; unknown,
// blocked, and missing observations are excluded, as they are on the page.
type targetHistoryItem struct {
	Date     string `json:"date"`
	Judged   int    `json:"judged"`
	Up       int    `json:"up"`
	Degraded int    `json:"degraded"`
	Down     int    `json:"down"`
	State    string `json:"state"`
}

// serveTargetHistory returns the 30 UTC days behind a target's daily strip.
// It reads the same one bounded daily series as the page and CSV, so a client
// and a browser cannot disagree about a day. The current UTC day is excluded,
// matching the closed days the strip draws; an unknown target is a 404, while
// a known target with no history is 30 "no data" rows rather than an empty
// list.
func (s *server) serveTargetHistory(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Probes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target history is not configured")
		return
	}

	exists, err := s.deps.Probes.TargetExists(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target history unavailable")
		return
	}
	if !exists {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	now := time.Now().UTC()
	points, err := s.deps.Probes.Series(r.Context(), id, vantage, "1d", now.Add(-uptime.Window()), now)
	if err != nil {
		s.deps.Logger.Error("target history failed",
			"event", "target_history_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target history unavailable")
		return
	}

	out := historyItems(now, points)
	writeData(w, r, out, &Meta{Count: len(out)})
}

// historyItems turns daily rollups into the shared 30-day JSON shape used by
// both the target history and sector/country group history endpoints. The
// internal no-data token is rendered as the two words "no data".
func historyItems(now time.Time, points []store.Rollup) []targetHistoryItem {
	days := uptime.Days(now, points)
	out := make([]targetHistoryItem, 0, len(days))
	for _, day := range days {
		state := day.State
		if state == uptime.DayNoData {
			state = "no data"
		}
		out = append(out, targetHistoryItem{
			Date:     day.Date,
			Judged:   day.Judged,
			Up:       day.Up,
			Degraded: day.Degraded,
			Down:     day.Down,
			State:    state,
		})
	}
	return out
}
