package web

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

const (
	groupHistorySector  = "sector"
	groupHistoryCountry = "country"
)

// groupHistoryHref is the CSV export for one real sector or country group.
// Sector names can contain a slash (the directory loader makes the path the
// taxonomy), so each segment is escaped instead of escaping the slash itself.
func groupHistoryHref(kind, name string) string {
	segments := strings.Split(name, "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}
	base := "/sectors/"
	if kind == groupHistoryCountry {
		base = "/countries/"
	}
	return base + strings.Join(segments, "/") + "/history.csv"
}

// parseGroupHistoryPath accepts only /sectors/{id}/history.csv and
// /countries/{cc}/history.csv. The id may contain slashes because sector names
// do; a blank id or a different suffix is not a group export.
func parseGroupHistoryPath(path string) (kind, id string, ok bool) {
	switch {
	case strings.HasPrefix(path, "/sectors/"):
		kind = groupHistorySector
		path = strings.TrimPrefix(path, "/sectors/")
	case strings.HasPrefix(path, "/countries/"):
		kind = groupHistoryCountry
		path = strings.TrimPrefix(path, "/countries/")
	default:
		return "", "", false
	}
	id, ok = strings.CutSuffix(path, "/history.csv")
	if !ok || id == "" {
		return "", "", false
	}
	return kind, id, true
}

// groupMemberTargets mirrors the board's group membership: unmeasurable
// targets are in the quiet bucket, not their sector or country group, so they
// are not part of that group's history either. Country matching is
// case-insensitive because a reader may type the code in upper case.
func groupMemberTargets(targets []board.Target, kind, id string) []board.Target {
	out := make([]board.Target, 0, len(targets))
	for _, t := range targets {
		if t.State == board.StateUnmeasurable || t.Measurability == "unmeasurable" {
			continue
		}
		switch kind {
		case groupHistorySector:
			if t.Sector != id {
				continue
			}
		case groupHistoryCountry:
			if !strings.EqualFold(t.Country, id) {
				continue
			}
		default:
			return nil
		}
		out = append(out, t)
	}
	return out
}

// annotateGroupHistory fills the 30-day strip on sector and country group
// headers. One daily read covers every member of every group on the page; the
// groups are then slices of that result. A missing batch reader, a failed read,
// and a lens without a history leave the strip off rather than drawing an
// invented one.
func (s *server) annotateGroupHistory(ctx context.Context, groups []groupView, mode string) {
	scope, ok := baselineScope(mode)
	if !ok || s.deps.SeriesBatch == nil {
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	ids := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for gi := range groups {
		if groups[gi].Muted {
			continue
		}
		if _, ok := scopeMember(scope, groups[gi].Name); !ok {
			continue
		}
		for _, tile := range groups[gi].Targets {
			if _, exists := seen[tile.ID]; exists {
				continue
			}
			seen[tile.ID] = struct{}{}
			ids = append(ids, tile.ID)
		}
	}
	if len(ids) == 0 {
		return
	}

	now := s.now().UTC()
	series, err := s.deps.SeriesBatch.SeriesForTargets(
		ctx, ids, vantage, "1d", now.Add(-dailyUptimeWindow()), now)
	if err != nil {
		s.deps.Logger.Warn("group history failed",
			"event", "group_history_failed", "component", "http", "scope", scope, "error", err)
		return
	}

	for gi := range groups {
		if groups[gi].Muted {
			continue
		}
		name, ok := scopeMember(scope, groups[gi].Name)
		if !ok {
			continue
		}
		var points []store.Rollup
		for _, tile := range groups[gi].Targets {
			points = append(points, series[tile.ID]...)
		}
		groups[gi].History = uptimeDays(now, points)
		groups[gi].HistoryHref = groupHistoryHref(scope, name)
	}
}

// handleGroupHistory writes the 30 UTC days behind a sector or country group
// strip. It is the same export shape as a target's history.csv: one bounded
// daily read for the whole group, never a query per member or per day.
func (s *server) handleGroupHistory(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := parseGroupHistoryPath(r.URL.Path)
	if !ok {
		http.Error(w, "no such group", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, uptimeNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("group history read failed",
			"event", "group_history_failed", "component", "http", "scope", kind,
			"group", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, uptimeUnavailableNote, http.StatusServiceUnavailable)
		return
	}
	members := groupMemberTargets(targets, kind, id)
	if len(members) == 0 {
		http.Error(w, "no such group", http.StatusNotFound)
		return
	}
	if s.deps.SeriesBatch == nil {
		http.Error(w, uptimeNotConfiguredNote, http.StatusServiceUnavailable)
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
	now := targetPageNow()
	series, err := s.deps.SeriesBatch.SeriesForTargets(
		r.Context(), ids, vantage, "1d", now.Add(-dailyUptimeWindow()), now)
	if err != nil {
		s.deps.Logger.Warn("group history csv failed",
			"event", "group_history_csv_failed", "component", "http", "scope", kind,
			"group", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, uptimeUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var points []store.Rollup
	for _, t := range members {
		points = append(points, series[t.ID]...)
	}

	var buf bytes.Buffer
	if err := writeUptimeHistoryCSV(&buf, uptimeDays(now, points)); err != nil {
		s.deps.Logger.Error("group history csv failed",
			"event", "group_history_csv_failed", "component", "http", "scope", kind,
			"group", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, uptimeUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+groupHistoryFilename(kind, id)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// groupHistoryFilename keeps the kind and the group id in the download name
// while reusing the target writer's conservative quoting rules.
func groupHistoryFilename(kind, id string) string {
	return kind + "-" + historyCSVFilename(id)
}
