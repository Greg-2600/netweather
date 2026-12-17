package api

import (
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

// worldItem is one country row of the world view, using the same field names
// and values as the CSV columns except that per-state counts are numbers.
type worldItem struct {
	Code           string `json:"code"`
	Targets        int    `json:"targets"`
	Worst          string `json:"worst"`
	Down           int    `json:"down"`
	Degraded       int    `json:"degraded"`
	Blocked        int    `json:"blocked"`
	Unknown        int    `json:"unknown"`
	ConfigError    int    `json:"config_error"`
	Unmeasurable   int    `json:"unmeasurable"`
	UpReachability int    `json:"up_reachability"`
	Up             int    `json:"up"`
	Feed           string `json:"feed,omitempty"`
	FeedSeverity   string `json:"feed_severity,omitempty"`
	Level          string `json:"level,omitempty"`
	LevelSource    string `json:"level_source,omitempty"`
	LevelRaw       string `json:"level_raw,omitempty"`
}

// handleWorld returns the same worst-first country rows the world page renders
// and world.csv exports, from board.SummarizeCountries and the same one-query
// feed overlay and bounded level reads. An unconfigured or failed source is
// 503; a missing or failed optional evidence reader leaves those fields off
// rather than failing the country rows.
func (s *server) handleWorld(w http.ResponseWriter, r *http.Request) {
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"World is not configured on this instance.")
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("world snapshot failed",
			"event", "world_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"World is temporarily unavailable.")
		return
	}

	overlay := map[string]store.ExternalEvent{}
	if s.deps.CountryEvents != nil {
		events, err := s.deps.CountryEvents.RecentCountryEvents(
			r.Context(), time.Now().UTC().Add(-24*time.Hour))
		if err != nil {
			s.deps.Logger.Warn("world overlay failed",
				"event", "world_overlay_failed", "component", "http",
				"request_id", requestIDFrom(r), "error", err)
		} else {
			overlay = events
		}
	}

	levels := map[string]store.CountryLevel{}
	if s.deps.CountryLevels != nil {
		stored, err := s.deps.CountryLevels.CountryLevels(r.Context())
		if err != nil {
			s.deps.Logger.Warn("world level snapshot failed",
				"event", "world_level_failed", "component", "http",
				"request_id", requestIDFrom(r), "error", err)
		} else {
			levels = stored
		}
	}

	summaries := board.SummarizeCountries(targets, overlay, levels)
	out := make([]worldItem, 0, len(summaries))
	for _, row := range summaries {
		out = append(out, worldItem{
			Code:           row.Code,
			Targets:        row.Count,
			Worst:          row.Worst.Text(),
			Down:           row.Counts[board.StateDown],
			Degraded:       row.Counts[board.StateDegraded],
			Blocked:        row.Counts[board.StateBlocked],
			Unknown:        row.Counts[board.StateUnknown],
			ConfigError:    row.Counts[board.StateConfigError],
			Unmeasurable:   row.Counts[board.StateUnmeasurable],
			UpReachability: row.Counts[board.StateUpReachability],
			Up:             row.Counts[board.StateUp],
			Feed:           row.Feed,
			FeedSeverity:   row.FeedSeverity,
			Level:          row.FeedLevel,
			LevelSource:    row.FeedLevelSrc,
			LevelRaw:       row.FeedLevelRaw,
		})
	}

	writeData(w, r, out, &Meta{Count: len(out)})
}
