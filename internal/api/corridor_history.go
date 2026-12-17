package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/store"
)

// corridorHistoryItem is one sample behind a corridor's 24-hour sparkline. The
// JSON field names match the columns of /corridors/{id}/history.csv: timestamp
// (RFC 3339 UTC), effective vantage, like-with-like series key, path RTT, far
// side loss percentage, and whether the sample produced a path estimate.
type corridorHistoryItem struct {
	Timestamp string  `json:"timestamp"`
	Vantage   string  `json:"vantage"`
	Series    string  `json:"series"`
	RTTMS     float64 `json:"rtt_ms"`
	Loss      float64 `json:"loss"`
	OK        bool    `json:"ok"`
}

// handleCorridorSubtree routes /api/v1/corridors/{id}/... . The only child
// today is the 24-hour history series behind the corridor sparkline.
func (s *server) handleCorridorSubtree(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/history") {
		onlyGET(s.handleCorridorHistory)(w, r)
		return
	}
	writeError(w, r, http.StatusNotFound, CodeNotFound, "no such endpoint")
}

// handleCorridorHistory returns the current-series-filtered 24-hour samples
// behind one corridor's sparkline, from the same bounded read as the page and
// /corridors/{id}/history.csv. An unknown corridor is 404, a missing or failed
// corridor reader is 503, and a known corridor with no samples is an empty
// list rather than an error.
func (s *server) handleCorridorHistory(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/corridors/")
	id, ok := strings.CutSuffix(rest, "/history")
	if !ok || id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such corridor")
		return
	}
	if s.deps.Corridors == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "corridors are not configured")
		return
	}

	var plans map[string]corridor.Plan
	if s.deps.CorridorPlans != nil {
		plans = s.deps.CorridorPlans.CorridorPlans(r.Context())
	}

	var statuses []store.CorridorStatus
	var err error
	if plans != nil {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context(), corridorSeriesMap(plans))
	} else {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context())
	}
	if err != nil {
		s.deps.Logger.Warn("corridor history failed",
			"event", "corridor_history_failed", "component", "http",
			"corridor_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "corridors unavailable")
		return
	}

	found := false
	for _, status := range statuses {
		if status.Corridor.ID == id {
			found = true
			break
		}
	}
	if !found {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such corridor")
		return
	}

	now := time.Now().UTC()
	var samples map[string][]store.CorridorSample
	if plans != nil {
		samples, err = s.deps.Corridors.CorridorSeries(r.Context(), now.Add(-24*time.Hour), corridorSeriesMap(plans))
	} else {
		samples, err = s.deps.Corridors.CorridorSeries(r.Context(), now.Add(-24*time.Hour))
	}
	if err != nil {
		s.deps.Logger.Warn("corridor history failed",
			"event", "corridor_history_failed", "component", "http",
			"corridor_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "corridors unavailable")
		return
	}

	series := samples[id]
	out := make([]corridorHistoryItem, 0, len(series))
	for _, sample := range series {
		out = append(out, corridorHistoryItem{
			Timestamp: sample.TS.UTC().Format(time.RFC3339),
			Vantage:   sample.Vantage,
			Series:    sample.Series,
			RTTMS:     sample.RTTMS,
			Loss:      sample.Loss,
			OK:        sample.OK,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
