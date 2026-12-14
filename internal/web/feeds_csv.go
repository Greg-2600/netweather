package web

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strconv"
)

const (
	feedsDefaultLimit = 50
	feedsMaxLimit     = 200
)

// feedEventCSVHeader is the CSV column contract for the bounded recent feed
// events the feeds page renders. country and asn are empty when the feed did
// not supply them, and ended_at is empty while the event is ongoing.
var feedEventCSVHeader = []string{
	"feed", "kind", "severity", "country", "asn", "external_id",
	"started_at", "observed_at", "ended_at",
}

// parseFeedsLimit applies the feeds page's bounded event window: default 50,
// positive integers up to 200, and a 400 text for anything else. The HTML page
// and the CSV export share it so they cannot disagree about the limit.
func parseFeedsLimit(r *http.Request) (int, error) {
	limit := feedsDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return 0, errors.New("invalid limit")
		}
		if n > feedsMaxLimit {
			n = feedsMaxLimit
		}
		limit = n
	}
	return limit, nil
}

// handleFeedsCSV exports the same bounded newest-first events the feeds page
// reads, through the same provider calls, limit handling, and session gate.
func (s *server) handleFeedsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	limit, err := parseFeedsLimit(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	view, err := s.buildFeedsData(r.Context(), limit)
	if err != nil {
		s.deps.Logger.Error("feed events csv failed",
			"event", "feed_events_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "feeds unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(view.Events) > limit {
		view.Events = view.Events[:limit]
	}

	var buf bytes.Buffer
	if err := writeFeedEventsCSV(&buf, view.Events); err != nil {
		s.deps.Logger.Error("feed events csv failed",
			"event", "feed_events_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "feeds unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="feeds.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeFeedEventsCSV encodes the events with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// An empty event list is the header alone.
func writeFeedEventsCSV(w io.Writer, rows []feedEventView) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), feedEventCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(feedEventCSVRecord(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func feedEventCSVRecord(row feedEventView) []string {
	asn := ""
	if row.ASN > 0 {
		asn = strconv.Itoa(row.ASN)
	}
	return []string{
		row.Feed,
		row.Kind,
		strconv.FormatFloat(row.Severity, 'f', -1, 64),
		row.Country,
		asn,
		row.ExternalID,
		row.StartedAt,
		row.ObservedAt,
		row.EndedAt,
	}
}
