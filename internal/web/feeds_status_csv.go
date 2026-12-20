package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// feedsStatusCSVHeader is the CSV column contract for the feed-health table
// the feeds page renders. last_ok_at and next_poll_at are empty when the feed
// has no recorded time, status is stale, error, or ok, and last_error is empty
// when the feed has no recorded error.
var feedsStatusCSVHeader = []string{
	"feed", "last_ok_at", "next_poll_at", "consecutive_failures", "status", "last_error",
}

// handleFeedsStatusCSV exports the same feed-health rows the feeds page
// renders, in the same order and from the same state read, without reading the
// event log. It shares the feeds page's session gate.
func (s *server) handleFeedsStatusCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var states []store.FeedState
	if s.deps.Feeds != nil {
		got, err := s.deps.Feeds.FeedStates(r.Context())
		if err != nil {
			s.deps.Logger.Error("feed status csv failed",
				"event", "feed_status_csv_failed", "component", "http",
				"request_id", requestIDFrom(r), "error", err)
			http.Error(w, "feeds unavailable", http.StatusServiceUnavailable)
			return
		}
		states = got
	}

	var buf bytes.Buffer
	if err := writeFeedStatusCSV(&buf, buildFeedStateRows(states, time.Now().UTC())); err != nil {
		s.deps.Logger.Error("feed status csv failed",
			"event", "feed_status_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "feeds unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="feeds-status.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeFeedStatusCSV encodes the rows with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// No configured feed is the header alone.
func writeFeedStatusCSV(w io.Writer, rows []feedStateView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), feedsStatusCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(feedStatusCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func feedStatusCSVRecord(row feedStateView) []string {
	return []string{
		row.Feed,
		row.LastOKAt,
		row.NextPollAt,
		strconv.Itoa(row.ConsecutiveFailures),
		row.Status,
		row.LastErr,
	}
}
