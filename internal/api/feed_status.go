package api

import (
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// feedStatusStaleAfter is the same 30-minute staleness threshold the feeds page
// and feeds/status.csv use. A feed with no recorded success is stale too.
const feedStatusStaleAfter = 30 * time.Minute

// feedStatusItem is one feed-health row behind the feeds page and its
// feeds/status.csv export. The JSON field names match the CSV columns: times
// are RFC 3339 UTC (empty when unknown), status is stale, error, or ok, and
// last_error is empty when the feed has no recorded error.
type feedStatusItem struct {
	Feed                string `json:"feed"`
	LastOKAt            string `json:"last_ok_at"`
	NextPollAt          string `json:"next_poll_at"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	Status              string `json:"status"`
	LastError           string `json:"last_error"`
}

// handleFeedStatus returns the same feed-health rows the feeds page renders and
// feeds/status.csv exports, in the same order, from one FeedStates read and
// without reading the event log. A missing feed reader or no state rows is an
// empty list, matching the page and CSV, and a failed state read is 503.
func (s *server) handleFeedStatus(w http.ResponseWriter, r *http.Request) {
	var states []store.FeedState
	if s.deps.Feeds != nil {
		got, err := s.deps.Feeds.FeedStates(r.Context())
		if err != nil {
			s.deps.Logger.Error("feed status failed",
				"event", "feed_status_failed", "component", "http",
				"request_id", requestIDFrom(r), "error", err)
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "feeds unavailable")
			return
		}
		states = got
	}

	now := time.Now().UTC()
	out := make([]feedStatusItem, 0, len(states))
	for _, st := range states {
		item := feedStatusItem{
			Feed:                st.Feed,
			ConsecutiveFailures: st.ConsecutiveFailures,
			LastError:           st.LastErr,
		}
		stale := true
		if !st.LastOKAt.IsZero() {
			item.LastOKAt = st.LastOKAt.UTC().Format(time.RFC3339)
			stale = now.Sub(st.LastOKAt) > feedStatusStaleAfter
		}
		if !st.NextPollAt.IsZero() {
			item.NextPollAt = st.NextPollAt.UTC().Format(time.RFC3339)
		}
		switch {
		case stale:
			item.Status = "stale"
		case item.LastError != "":
			item.Status = "error"
		default:
			item.Status = "ok"
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
