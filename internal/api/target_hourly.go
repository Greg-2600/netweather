package api

import (
	"net/http"
	"strings"
	"time"
)

// targetHourlyItem is one hourly rollup behind the target page's Last 24 hours
// strip and its hourly.csv export. The JSON field names match the CSV columns:
// time is the RFC 3339 UTC bucket start, healthy is up + degraded, and the EWMA
// columns are smoothed milliseconds where zero means no latency sample.
type targetHourlyItem struct {
	Time         string `json:"time"`
	Observations int    `json:"observations"`
	Up           int    `json:"up"`
	Degraded     int    `json:"degraded"`
	Down         int    `json:"down"`
	Blocked      int    `json:"blocked"`
	Unknown      int    `json:"unknown"`
	Healthy      int    `json:"healthy"`
	Ewma50MS     int    `json:"ewma_50_ms"`
	Ewma95MS     int    `json:"ewma_95_ms"`
}

// serveTargetHourly returns the oldest-first hourly buckets behind a target's
// Last 24 hours strip from the same bounded 1h series read as the page and CSV.
// An unknown target is 404, and a missing or failed series reader is 503. A
// known target with no hourly rollups is an empty list, not an error.
func (s *server) serveTargetHourly(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Probes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "24-hour history is not configured on this instance.")
		return
	}

	exists, err := s.deps.Probes.TargetExists(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "24-hour history is temporarily unavailable.")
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
	points, err := s.deps.Probes.Series(r.Context(), id, vantage, "1h",
		now.Add(-24*time.Hour), now)
	if err != nil {
		s.deps.Logger.Error("target hourly history failed",
			"event", "target_hourly_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "24-hour history is temporarily unavailable.")
		return
	}

	out := make([]targetHourlyItem, 0, len(points))
	for _, point := range points {
		out = append(out, targetHourlyItem{
			Time:         point.Bucket.UTC().Format(time.RFC3339),
			Observations: point.N,
			Up:           point.Up,
			Degraded:     point.Degraded,
			Down:         point.Down,
			Blocked:      point.Blocked,
			Unknown:      point.Unknown,
			Healthy:      point.Up + point.Degraded,
			Ewma50MS:     point.Ewma50MS,
			Ewma95MS:     point.Ewma95MS,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
