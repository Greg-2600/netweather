package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/uptime"
)

// parseGroupHistoryAPIPath accepts only /api/v1/sectors/{id}/history and
// /api/v1/countries/{cc}/history. A sector id may contain slashes because the
// directory loader makes the folder path the sector (financial/banking). A
// blank id or any other suffix is not a group history path.
func parseGroupHistoryAPIPath(path string) (kind, id string, ok bool) {
	switch {
	case strings.HasPrefix(path, "/api/v1/sectors/"):
		kind = board.GroupSector
		path = strings.TrimPrefix(path, "/api/v1/sectors/")
	case strings.HasPrefix(path, "/api/v1/countries/"):
		kind = board.GroupCountry
		path = strings.TrimPrefix(path, "/api/v1/countries/")
	default:
		return "", "", false
	}
	if !strings.HasSuffix(path, "/history") {
		return "", "", false
	}
	id = strings.TrimSuffix(path, "/history")
	if id == "" {
		return "", "", false
	}
	return kind, id, true
}

// handleGroupHistory returns the 30 UTC days behind a sector or country group
// strip, from the same membership rule, one daily batch read, and classification
// as the board and its group CSV exports. An unknown or synthetic group is 404,
// and an unconfigured or failed source or batch reader is 503.
func (s *server) handleGroupHistoryAPI(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/history") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such group")
		return
	}
	kind, id, ok := parseGroupHistoryAPIPath(r.URL.Path)
	if !ok {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such group")
		return
	}
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Historical uptime is not configured on this instance.")
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("group history read failed",
			"event", "group_history_failed", "component", "http", "scope", kind,
			"group", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Historical uptime is temporarily unavailable.")
		return
	}
	members := board.GroupMembers(targets, kind, id)
	if len(members) == 0 {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such group")
		return
	}
	if s.deps.SeriesBatch == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Historical uptime is not configured on this instance.")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	ids := make([]string, 0, len(members))
	for _, t := range members {
		ids = append(ids, t.ID)
	}
	now := time.Now().UTC()
	series, err := s.deps.SeriesBatch.SeriesForTargets(
		r.Context(), ids, vantage, "1d", now.Add(-uptime.Window()), now)
	if err != nil {
		s.deps.Logger.Warn("group history failed",
			"event", "group_history_failed", "component", "http", "scope", kind,
			"group", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Historical uptime is temporarily unavailable.")
		return
	}

	var points []store.Rollup
	for _, t := range members {
		points = append(points, series[t.ID]...)
	}
	out := historyItems(now, points)
	writeData(w, r, out, &Meta{Count: len(out)})
}
